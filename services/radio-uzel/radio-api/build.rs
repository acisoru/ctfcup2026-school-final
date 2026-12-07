use std::env;
use std::fs;
use std::path::Path;

fn main() {
    let key = env::var("RADIO_AEAD_KEY").unwrap_or_default();
    if key.len() != 64 {
        panic!("RADIO_AEAD_KEY must contain 64 hex characters");
    }
    let mut bytes = [0u8; 32];
    for i in 0..32 {
        bytes[i] = u8::from_str_radix(&key[2 * i..2 * i + 2], 16).expect("hex key");
    }
    let out_dir = env::var("OUT_DIR").expect("OUT_DIR");
    let path = Path::new(&out_dir).join("key.rs");
    let mut source = String::from("pub const AEAD_KEY: [u8; 32] = [\n");
    for b in bytes {
        source.push_str(&format!("    0x{:02x},\n", b));
    }
    source.push_str("];\n");
    fs::write(path, source).expect("write generated key");
    println!("cargo:rerun-if-changed=build.rs");
    println!("cargo:rerun-if-env-changed=RADIO_AEAD_KEY");
}
