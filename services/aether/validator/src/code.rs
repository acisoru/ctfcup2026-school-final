use crate::container::u32_be;
use crate::ValidatorError;

const OP_INT_CODE_END: u8 = 3;
const OP_SEND: u8 = 20;
const OP_LOOP_REC: u8 = 23;
const OP_WAIT: u8 = 25;
const OP_WAIT_TIMEOUT: u8 = 26;

const MAX_OPERAND_DEPTH: u32 = 8;

const OPCODE_ARITY: &[u8] = &[
    1, 3, 0, 2, 3, 2, 2, 3, 2, 4, 5, 2, 3, 2, 3, 2, 1, 1, 0, 0, 0, 0, 2, 1, 1, 2, 4, 4, 4, 4, 4, 4,
    4, 4, 4, 4, 4, 3, 3, 3, 3, 3, 3, 3, 2, 2, 2, 2, 2, 2, 2, 2, 2, 2, 2, 2, 2, 3, 3, 3, 1, 2, 1, 2,
    3, 3, 3, 3, 3, 2, 1, 1, 0, 1, 1, 3, 2, 2, 2, 5, 5, 5, 4, 2, 1, 1, 2, 2, 5, 5, 5, 2, 1, 0, 1, 2,
    2, 4, 4, 4, 4, 3, 1, 2, 1, 1, 1, 2, 6, 3, 5, 1, 2, 2, 3, 5, 7, 7, 7, 5, 3, 2, 2, 5, 6, 2, 2, 2,
    2, 1, 3, 4, 0, 8, 6, 2, 6, 5, 4, 5, 4, 5, 4, 3, 3, 3, 3, 3, 0, 1, 1, 7, 1, 5, 5, 2, 3, 3, 4, 0,
    0, 2, 2, 2, 3, 4, 3, 2, 2, 4, 3, 1, 2, 1, 1, 1, 6, 3, 0, 1, 5, 3, 2, 4, 6, 2, 4, 3, 6, 3, 5,
];

pub(crate) fn scan(payload: &[u8]) -> Result<Option<String>, ValidatorError> {
    let sub = u32_be(payload)? as usize;
    let start = 4usize
        .checked_add(sub)
        .filter(|s| *s <= payload.len())
        .ok_or_else(|| ValidatorError::Truncated("Code header".to_string()))?;
    let code = &payload[start..];
    let mut pos = 0usize;
    while pos < code.len() {
        let op = code[pos];
        pos += 1;
        match op {
            OP_SEND => return Ok(Some("send operator not allowed".to_string())),
            OP_LOOP_REC | OP_WAIT | OP_WAIT_TIMEOUT => {
                return Ok(Some("receive not allowed".to_string()))
            }
            OP_INT_CODE_END => break,
            _ => {}
        }
        let arity = *OPCODE_ARITY
            .get((op as usize).wrapping_sub(1))
            .ok_or_else(|| ValidatorError::Truncated(format!("unknown opcode {}", op)))?;
        for _ in 0..arity {
            pos = skip_operand(code, pos, 0)?.0;
        }
    }
    Ok(None)
}

fn skip_operand(code: &[u8], pos: usize, depth: u32) -> Result<(usize, usize), ValidatorError> {
    if depth > MAX_OPERAND_DEPTH {
        return Err(ValidatorError::Truncated(
            "operand nesting too deep".to_string(),
        ));
    }
    let trunc = || ValidatorError::Truncated("code operand".to_string());
    let b = *code.get(pos).ok_or_else(trunc)?;
    let tag = b & 7;
    if tag == 7 {
        let kind = b >> 4;
        let mut p = pos + 1;
        match kind {
            0 => {
                if p.checked_add(8).is_none_or(|e| e > code.len()) {
                    return Err(trunc());
                }
                Ok((p + 8, 0))
            }
            1 => {
                let (np, n) = skip_operand(code, p, depth + 1)?;
                p = np;
                for _ in 0..n {
                    p = skip_operand(code, p, depth + 1)?.0;
                }
                Ok((p, 0))
            }
            2 | 4 => skip_operand(code, p, depth + 1),
            5 => {
                p = skip_operand(code, p, depth + 1)?.0;
                skip_operand(code, p, depth + 1)
            }
            3 => {
                let (np, n) = skip_operand(code, p, depth + 1)?;
                p = np;
                let total = n.checked_mul(2).ok_or_else(trunc)?;
                for _ in 0..total {
                    p = skip_operand(code, p, depth + 1)?.0;
                }
                Ok((p, 0))
            }
            _ => Err(ValidatorError::Truncated(format!(
                "unknown extended tag {:#x} at {}",
                b, pos
            ))),
        }
    } else if b & 0x08 == 0 {
        Ok((pos + 1, (b >> 4) as usize))
    } else if b & 0x10 == 0 {
        let b2 = *code.get(pos + 1).ok_or_else(trunc)?;
        Ok((pos + 2, (((b >> 5) as usize) << 8) | b2 as usize))
    } else {
        let l = (b >> 5) as usize;
        let (mut p, len) = if l < 7 {
            (pos + 1, l + 2)
        } else {
            let (np, n) = skip_operand(code, pos + 1, depth + 1)?;
            (np, n.checked_add(9).ok_or_else(trunc)?)
        };
        let mut v = 0usize;
        for i in 0..len {
            let byte = *code.get(p + i).ok_or_else(trunc)?;
            v = v.wrapping_shl(8) | byte as usize;
        }
        p += len;
        Ok((p, v))
    }
}
