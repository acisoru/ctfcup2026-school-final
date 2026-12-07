mod code;
mod container;
mod policy;

#[cfg(test)]
mod tests;

use thiserror::Error;

#[derive(Debug, Clone, PartialEq)]
pub enum ValidationResult {
    Accept,
    Reject(String),
}

#[derive(Error, Debug)]
pub enum ValidatorError {
    #[error("Not a BEAM container: {0}")]
    BadContainer(String),
    #[error("Truncated or malformed chunk: {0}")]
    Truncated(String),
}

pub fn validate_beam(beam: &[u8]) -> Result<ValidationResult, ValidatorError> {
    let module = container::parse(beam)?;
    Ok(policy::check(&module))
}
