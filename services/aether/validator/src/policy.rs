use crate::container::Module;
use crate::ValidationResult;

const ALLOWED_MODULES: &[&str] = &["erlang", "lists", "maps", "math"];

const DISALLOWED_MODULES: &[&str] = &[
    "os",
    "file",
    "io",
    "gen_server",
    "gen_statem",
    "supervisor",
    "ets",
    "dets",
    "mnesia",
    "proc_lib",
    "code",
    "erl_eval",
    "net_kernel",
    "rpc",
    "erpc",
    "global",
    "pg",
];

const DISALLOWED_MODULE_PREFIXES: &[&str] = &["aether_"];

pub(crate) const ALLOWED_ERLANG_FUNS: &[&str] = &[
    "+",
    "-",
    "*",
    "/",
    "div",
    "rem",
    "band",
    "bor",
    "bxor",
    "bnot",
    "bsl",
    "bsr",
    "==",
    "/=",
    "=:=",
    "=/=",
    "<",
    ">",
    "=<",
    ">=",
    "not",
    "and",
    "or",
    "xor",
    "andalso",
    "orelse",
    "++",
    "--",
    "is_atom",
    "is_binary",
    "is_bitstring",
    "is_boolean",
    "is_float",
    "is_function",
    "is_integer",
    "is_list",
    "is_map",
    "is_map_key",
    "is_number",
    "is_tuple",
    "is_pid",
    "is_reference",
    "is_port",
    "is_record",
    "abs",
    "min",
    "max",
    "trunc",
    "round",
    "floor",
    "ceil",
    "float",
    "length",
    "hd",
    "tl",
    "element",
    "setelement",
    "tuple_size",
    "size",
    "byte_size",
    "bit_size",
    "map_size",
    "map_get",
    "binary_part",
    "iolist_size",
    "make_tuple",
    "append_element",
    "self",
    "list_to_binary",
    "binary_to_list",
    "iolist_to_binary",
    "atom_to_list",
    "atom_to_binary",
    "integer_to_list",
    "list_to_integer",
    "integer_to_binary",
    "binary_to_integer",
    "float_to_list",
    "list_to_tuple",
    "tuple_to_list",
    "float_to_binary",
    "binary_to_float",
    "list_to_float",
    "error",
    "throw",
    "nif_error",
    "get_module_info",
    "apply",
    "binary_to_atom",
    "binary_to_existing_atom",
    "list_to_atom",
    "list_to_existing_atom",
];

pub(crate) fn check(module: &Module) -> ValidationResult {
    let real_exports: Vec<&(String, u32)> = module
        .exports
        .iter()
        .filter(|(n, _)| n != "module_info")
        .collect();
    if real_exports.len() != 1 {
        return ValidationResult::Reject(format!(
            "expected exactly one export classify/1, found {} real exports",
            real_exports.len()
        ));
    }
    let (name, arity) = real_exports[0];
    if name != "classify" || *arity != 1 {
        return ValidationResult::Reject(format!(
            "expected export classify/1, found {}/{}",
            name, arity
        ));
    }

    for (module, fun, _arity) in &module.imports {
        if let Some(reason) = import_violation(module, fun) {
            return ValidationResult::Reject(reason);
        }
    }

    if let Some(reason) = &module.code_violation {
        return ValidationResult::Reject(reason.clone());
    }

    ValidationResult::Accept
}

fn import_violation(module: &str, fun: &str) -> Option<String> {
    if DISALLOWED_MODULE_PREFIXES
        .iter()
        .any(|p| module.starts_with(p))
    {
        return Some(format!("calls to {} modules not allowed", module));
    }
    if DISALLOWED_MODULES.contains(&module) {
        return Some(format!("calls to module {} not allowed", module));
    }
    if !ALLOWED_MODULES.contains(&module) {
        return Some(format!("module {} not in allowlist", module));
    }
    if module == "erlang" && !ALLOWED_ERLANG_FUNS.contains(&fun) {
        return Some(format!("erlang:{} not allowed", fun));
    }
    None
}
