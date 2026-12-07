use crate::{code, ValidatorError};

pub(crate) struct Module {
    pub(crate) atoms: Vec<String>,
    pub(crate) imports: Vec<(String, String, u32)>,
    pub(crate) exports: Vec<(String, u32)>,
    pub(crate) code_violation: Option<String>,
}

pub(crate) fn parse(beam: &[u8]) -> Result<Module, ValidatorError> {
    if beam.len() < 12 {
        return Err(ValidatorError::BadContainer("too short".to_string()));
    }
    if &beam[0..4] != b"FOR1" {
        return Err(ValidatorError::BadContainer("bad magic".to_string()));
    }
    if &beam[8..12] != b"BEAM" {
        return Err(ValidatorError::BadContainer("not a BEAM IFF".to_string()));
    }
    let total_size = u32_be(&beam[4..8])? as usize;
    let end = std::cmp::min(8 + total_size, beam.len());

    let mut atoms: Vec<String> = Vec::new();
    let mut imports = Vec::new();
    let mut exports = Vec::new();
    let mut have_atom_chunk = false;
    let mut code_violation: Option<String> = None;
    let mut seen_chunks: Vec<[u8; 4]> = Vec::new();

    let mut off = 12usize;
    while off + 8 <= end {
        let name = &beam[off..off + 4];
        let size = u32_be(&beam[off + 4..off + 8])? as usize;
        let payload_start = off + 8;
        let payload_end = payload_start
            .checked_add(size)
            .ok_or_else(|| ValidatorError::Truncated("chunk size overflow".to_string()))?;
        if payload_end > end {
            return Err(ValidatorError::Truncated(
                "chunk payload exceeds container".to_string(),
            ));
        }
        let payload = &beam[payload_start..payload_end];

        if matches!(name, b"AtU8" | b"Atom" | b"ImpT" | b"ExpT" | b"Code") {
            let mut key = [0u8; 4];
            key.copy_from_slice(name);
            if &key == b"Atom" {
                key = *b"AtU8";
            }
            if seen_chunks.contains(&key) {
                return Err(ValidatorError::BadContainer(format!(
                    "duplicate {} chunk",
                    String::from_utf8_lossy(name)
                )));
            }
            seen_chunks.push(key);
        }

        match name {
            b"AtU8" | b"Atom" => {
                have_atom_chunk = true;
                atoms = parse_atoms(payload)?;
            }
            b"ImpT" => imports = parse_imports(payload, &atoms)?,
            b"ExpT" => exports = parse_exports(payload, &atoms)?,
            b"Code" => code_violation = code::scan(payload)?,
            _ => {}
        }

        off = (payload_end + 3) & !3usize;
    }

    if !have_atom_chunk {
        return Err(ValidatorError::BadContainer(
            "missing atom table".to_string(),
        ));
    }
    Ok(Module {
        atoms,
        imports,
        exports,
        code_violation,
    })
}

pub(crate) fn u32_be(b: &[u8]) -> Result<u32, ValidatorError> {
    if b.len() < 4 {
        return Err(ValidatorError::Truncated("u32".to_string()));
    }
    Ok(u32::from_be_bytes([b[0], b[1], b[2], b[3]]))
}

fn parse_atoms(payload: &[u8]) -> Result<Vec<String>, ValidatorError> {
    if payload.len() < 4 {
        return Err(ValidatorError::Truncated("AtU8 subheader".to_string()));
    }
    let mut rest = &payload[4..];
    let mut atoms = Vec::new();
    while !rest.is_empty() {
        let b = rest[0];
        let (len, off) = if b & 0x0f == 0 {
            match (b >> 4) as usize {
                0 => return Err(ValidatorError::Truncated("zero-length atom".to_string())),
                l => (l, 1usize),
            }
        } else {
            if rest.len() < 2 {
                return Err(ValidatorError::Truncated("atom length".to_string()));
            }
            (rest[1] as usize, 2usize)
        };
        if rest.len() < off + len {
            return Err(ValidatorError::Truncated("atom body".to_string()));
        }
        atoms.push(String::from_utf8_lossy(&rest[off..off + len]).into_owned());
        rest = &rest[off + len..];
    }
    Ok(atoms)
}

fn entries(payload: &[u8], chunk: &str) -> Result<Vec<[u32; 3]>, ValidatorError> {
    if payload.len() < 4 {
        return Err(ValidatorError::Truncated(format!("{} count", chunk)));
    }
    let count = u32_be(payload)? as usize;
    let mut rest = &payload[4..];
    if rest.len() < count * 12 {
        return Err(ValidatorError::Truncated(format!("{} entries", chunk)));
    }
    let mut out = Vec::with_capacity(count);
    for _ in 0..count {
        out.push([u32_be(rest)?, u32_be(&rest[4..])?, u32_be(&rest[8..])?]);
        rest = &rest[12..];
    }
    Ok(out)
}

fn parse_imports(
    payload: &[u8],
    atoms: &[String],
) -> Result<Vec<(String, String, u32)>, ValidatorError> {
    entries(payload, "ImpT")?
        .into_iter()
        .map(|[m, f, a]| Ok((atom_at(atoms, m)?, atom_at(atoms, f)?, a)))
        .collect()
}

fn parse_exports(payload: &[u8], atoms: &[String]) -> Result<Vec<(String, u32)>, ValidatorError> {
    entries(payload, "ExpT")?
        .into_iter()
        .map(|[n, a, _label]| Ok((atom_at(atoms, n)?, a)))
        .collect()
}

fn atom_at(atoms: &[String], idx: u32) -> Result<String, ValidatorError> {
    if idx == 0 || (idx as usize) > atoms.len() {
        return Err(ValidatorError::Truncated(format!(
            "atom index {} out of range",
            idx
        )));
    }
    Ok(atoms[(idx - 1) as usize].clone())
}
