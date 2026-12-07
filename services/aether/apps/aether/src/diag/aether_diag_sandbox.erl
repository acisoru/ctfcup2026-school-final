-module(aether_diag_sandbox).


-export([deadline_ms/0, erl_path/0, runner_args/2, sandbox_cmd/3, host_env/0]).

-define(DEFAULT_DEADLINE_MS, 3000).
-define(MIN_DEADLINE_MS, 100).
-define(MAX_DEADLINE_MS, 30000).
-define(AS_LIMIT, 536870912).
-define(FSIZE_LIMIT, 67108864).
-define(NOFILE_LIMIT, 256).
-define(NPROC_LIMIT, 128).

deadline_ms() ->
    case os:getenv("AETHER_DIAG_DEADLINE_MS") of
        false ->
            ?DEFAULT_DEADLINE_MS;
        Val ->
            try list_to_integer(Val) of
                N -> min(?MAX_DEADLINE_MS, max(?MIN_DEADLINE_MS, N))
            catch
                _:_ -> ?DEFAULT_DEADLINE_MS
            end
    end.

erl_path() ->
    Root = code:root_dir(),
    Candidates =
        [
            P
         || P <- [
                os:getenv("AETHER_DIAG_ERL"),
                filename:join([Root, "bin", "erl"]),
                filename:join([Root, "erts-" ++ erlang:system_info(version), "bin", "erl"]),
                os:find_executable("erl")
            ],
            is_list(P)
        ],
    case [P || P <- Candidates, filelib:is_regular(P)] of
        [P | _] -> {ok, P};
        [] -> {error, erl_not_found}
    end.

runner_args(Deadline, Sample) ->
    [
        "+MIscs",
        "32",
        "+S",
        "1:1",
        "+A",
        "1",
        "+P",
        "1024",
        "+Q",
        "1024",
        "+hmax",
        "4000000",
        "+hmaxk",
        "true",
        "-noshell",
        "-boot",
        "start_clean",
        "-pa",
        "/work",
        "-eval",
        "aether_diag_runner:main()",
        "-extra",
        integer_to_list(Deadline),
        lists:flatten(lists:join(",", [integer_to_list(N) || N <- Sample]))
    ].

host_env() ->
    [{K, false} || {K, _} <- [split_env(E) || E <- os:getenv()], K =/= "PATH"].

split_env(E) ->
    case string:split(E, "=") of
        [K, V] -> {K, V};
        [K] -> {K, ""}
    end.

-spec sandbox_cmd(file:filename(), file:filename(), [string()]) ->
    {ok, file:filename(), [string()]} | {error, sandbox_unavailable}.
sandbox_cmd(Dir, Erl, ErlArgs) ->
    case {os:find_executable("bwrap"), os:find_executable("prlimit")} of
        {Bwrap, Prlimit} when is_list(Bwrap), is_list(Prlimit) ->
            case in_system_path(Prlimit) of
                false ->
                    sandbox_missing("prlimit outside /usr, /bin, /sbin");
                true ->
                    ExtraBinds = extra_root_binds(Erl),
                    case data_dir_exposed(ExtraBinds) of
                        true ->
                            sandbox_missing("data dir inside a mounted OTP root");
                        false ->
                            {ok, Bwrap, bwrap_args(Dir, Erl, ErlArgs, ExtraBinds, Prlimit)}
                    end
            end;
        _ ->
            sandbox_missing("bwrap/prlimit not found")
    end.

sandbox_missing(Why) ->
    logger:error("[aether_diag] sandbox unavailable (~s); refusing to run~n", [Why]),
    {error, sandbox_unavailable}.

bwrap_args(Dir, Erl, ErlArgs, ExtraBinds, Prlimit) ->
    Deadline = deadline_ms(),
    [
        "--unshare-user",
        "--unshare-net",
        "--unshare-pid",
        "--unshare-ipc",
        "--unshare-uts",
        "--die-with-parent",
        "--new-session",
        "--ro-bind",
        "/usr",
        "/usr"
    ] ++
        compat_dirs() ++
        lists:append([["--ro-bind", B, B] || B <- ExtraBinds]) ++
        [
            "--proc",
            "/proc",
            "--dev",
            "/dev",
            "--tmpfs",
            "/tmp",
            "--ro-bind",
            Dir,
            "/work",
            "--chdir",
            "/work",
            "--clearenv",
            "--setenv",
            "PATH",
            "/usr/bin:/bin",
            "--setenv",
            "HOME",
            "/tmp",
            "--setenv",
            "ERL_CRASH_DUMP",
            "/dev/null",
            "--setenv",
            "ERL_CRASH_DUMP_SECONDS",
            "0"
        ] ++
        lists:append([
            ["--setenv", K, V]
         || K <- ["LANG", "LC_ALL", "LC_CTYPE"],
            V <- [os:getenv(K)],
            V =/= false
        ]) ++
        [
            "--",
            Prlimit,
            "--as=" ++ integer_to_list(?AS_LIMIT),
            "--cpu=" ++ integer_to_list(Deadline div 1000 + 3),
            "--fsize=" ++ integer_to_list(?FSIZE_LIMIT),
            "--nofile=" ++ integer_to_list(?NOFILE_LIMIT),
            "--nproc=" ++ integer_to_list(?NPROC_LIMIT),
            "--core=0",
            "--",
            Erl
            | ErlArgs
        ].

compat_dirs() ->
    lists:append([
        case file:read_link("/" ++ N) of
            {ok, Target} ->
                ["--symlink", Target, "/" ++ N];
            _ ->
                case filelib:is_dir("/" ++ N) of
                    true -> ["--ro-bind", "/" ++ N, "/" ++ N];
                    false -> []
                end
        end
     || N <- ["bin", "sbin", "lib", "lib64"]
    ]).

extra_root_binds(Erl) ->
    Roots = [code:root_dir(), filename:dirname(filename:dirname(Erl))],
    lists:usort([R || R <- Roots, R =/= "/", not in_system_path(R ++ "/")]).

in_system_path(P) ->
    lists:any(fun(Pre) -> lists:prefix(Pre, P) end, ["/usr/", "/bin/", "/sbin/"]).

data_dir_exposed(Binds) ->
    case os:getenv("AETHER_MNESIA_DIR") of
        false ->
            false;
        M ->
            Abs = filename:absname(M),
            lists:any(fun(B) -> lists:prefix(B ++ "/", Abs ++ "/") end, Binds)
    end.
