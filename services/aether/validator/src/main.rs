use aether_validator::{validate_beam, ValidationResult, ValidatorError};
use std::io::Read;

fn main() {
    let args: Vec<String> = std::env::args().skip(1).collect();
    let mut paths: Vec<String> = Vec::new();
    for arg in &args {
        if arg.starts_with("--") {
            println!("error:unknown option: {}", arg);
            std::process::exit(2);
        }
        paths.push(arg.clone());
    }
    if paths.len() > 1 {
        println!(
            "error:expected stdin or exactly one input file, got {} positional arguments",
            paths.len()
        );
        std::process::exit(2);
    }
    let path = paths.first();

    let mut input = Vec::new();
    let read = match &path {
        Some(p) => std::fs::File::open(p).and_then(|mut f| f.read_to_end(&mut input)),
        None => std::io::stdin().read_to_end(&mut input),
    };
    if let Err(e) = read {
        println!("error:failed to read input: {}", e);
        std::process::exit(2);
    }

    match validate_beam(&input) {
        Ok(ValidationResult::Accept) => {
            println!("accept");
            std::process::exit(0);
        }
        Ok(ValidationResult::Reject(reason)) => {
            println!("reject:{}", reason);
            std::process::exit(1);
        }
        Err(ValidatorError::BadContainer(d) | ValidatorError::Truncated(d)) => {
            println!("error:{}", d);
            std::process::exit(2);
        }
    }
}
