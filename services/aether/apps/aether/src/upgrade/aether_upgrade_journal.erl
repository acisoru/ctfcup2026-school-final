-module(aether_upgrade_journal).

-export([build_boot/0, prepare/2, reconcile/0, reconcile/2, sync_dir/1]).
-ifdef(TEST).
-export([recovery_release/2]).
-endif.

build_boot() ->
    Lib = filename:dirname(code:lib_dir(aether)),
    lists:foreach(fun(Vsn) ->
        Dir = filename:join([filename:dirname(Lib), "releases", Vsn]),
        ok = systools:make_script(filename:join(Dir, "aether"), [
            {path, [Lib ++ "/*/ebin"]}, {variables, [{"AETHER_LIB", Lib}]},
            {script_name, "start"}, {outdir, Dir}, no_warn_sasl
        ])
    end, ["v1", "v2"]).

prepare(Dir, Target) ->
    ok = aether_store:set_upgrade_phase(Target, in_progress),
    ok = write_atomic(filename:join(Dir, "upgrade.pending"), Target),
    sync_dir(Dir).

reconcile() ->
    Lib = filename:dirname(code:lib_dir(aether)),
    ok = reconcile(os:getenv("AETHER_RELEASES_DIR"), Lib).

reconcile(Dir, Lib) ->
    Pending = filename:join(Dir, "upgrade.pending"),
    ok = aether_store:init(),
    try
        case file:read_file(Pending) of
            {ok, Marker} ->
                {Target, Selected, Verdict} = recovery_decision(Dir, Marker),
                ok = restore_release(Dir, Lib, Selected),
                ok = record_verdict(Dir, Target, Verdict);
            {error, enoent} ->
                ok = restore_release(Dir, Lib, last_release(Dir))
        end
    after
        ok = aether_store:stop()
    end,
    ok = sync_dir(Dir),
    ok = delete_if_present(Pending),
    sync_dir(Dir).

marker_target(<<"v1">>) -> "v1";
marker_target(<<"v2">>) -> "v2";
marker_target(<<>>) -> "v2".

recovery_release(Marker, permanent) -> {marker_target(Marker), committed};
recovery_release(Marker, Phase) when
    Phase =:= in_progress; Phase =:= rolled_back; Phase =:= undefined
->
    Source = case marker_target(Marker) of "v1" -> "v2"; "v2" -> "v1" end,
    {Source, rolled_back}.

recovery_decision(Dir, <<>>) ->
    case phases() of
        {permanent, permanent} ->
            Vsn = legacy_release(Dir),
            Other = case Vsn of "v1" -> "v2"; "v2" -> "v1" end,
            ok = aether_store:set_upgrade_phase(Other, rolled_back),
            {Vsn, Vsn, committed};
        {in_progress, permanent} -> {"v1", "v2", rolled_back};
        {_, Phase} -> journal_decision(<<>>, Phase)
    end;
recovery_decision(_Dir, Marker) ->
    journal_decision(Marker, aether_store:upgrade_phase(marker_target(Marker))).

journal_decision(Marker, Phase) ->
    {Selected, Verdict} = recovery_release(Marker, Phase),
    {marker_target(Marker), Selected, Verdict}.

phases() ->
    {aether_store:upgrade_phase("v1"), aether_store:upgrade_phase("v2")}.

last_release(Dir) ->
    case phases() of
        {permanent, permanent} -> legacy_release(Dir);
        {_, permanent} -> "v2";
        _ -> "v1"
    end.

legacy_release(Dir) ->
    case {releases_version(Dir), selector_version(Dir)} of
        {Vsn, Vsn} when Vsn =/= undefined -> Vsn;
        {undefined, Vsn} when Vsn =/= undefined -> Vsn;
        {Vsn, undefined} when Vsn =/= undefined -> Vsn;
        _ -> error(ambiguous_legacy_release)
    end.

releases_version(Dir) ->
    case file:consult(filename:join(Dir, "RELEASES")) of
        {ok, [Releases]} when is_list(Releases) ->
            case [V || {release, "aether", V, _, _, permanent} <- Releases] of
                [Vsn] when Vsn =:= "v1"; Vsn =:= "v2" -> Vsn;
                _ -> undefined
            end;
        {error, enoent} -> undefined;
        _ -> error(ambiguous_legacy_release)
    end.

selector_version(Dir) ->
    case file:read_file(filename:join(Dir, "start_erl.data")) of
        {ok, Bytes} ->
            case string:lexemes(binary_to_list(Bytes), " \t\r\n") of
                [_Erts, Vsn] when Vsn =:= "v1"; Vsn =:= "v2" -> Vsn;
                [] -> undefined;
                _ -> error(ambiguous_legacy_release)
            end;
        {error, enoent} -> undefined;
        {error, Reason} -> error({selector_unreadable, Reason})
    end.

restore_release(Dir, Lib, Vsn) ->
    Rel = filename:join([Dir, Vsn, "aether.rel"]),
    {ok, [{release, {"aether", Vsn}, {erts, Erts}, Apps}]} = file:consult(Rel),
    {aether, AppVsn} = lists:keyfind(aether, 1, Apps),
    Scratch = filename:join(Dir, ".reconcile"),
    Staged = filename:join(Scratch, "RELEASES"),
    ok = filelib:ensure_dir(Staged),
    ok = release_handler:create_RELEASES(Scratch, Rel,
        [{aether, AppVsn, Lib}, {jsx, "3.1.0", Lib}]),
    ok = file:rename(Staged, filename:join(Dir, "RELEASES")),
    ok = file:del_dir(Scratch),
    write_atomic(filename:join(Dir, "start_erl.data"), [Erts, " ", Vsn, "\n"]).

record_verdict(Dir, Target, Verdict) ->
    Failed = filename:join(Dir, "upgrade.failed"),
    case Verdict of
        rolled_back -> ok = aether_store:set_upgrade_phase(Target, rolled_back);
        committed -> ok
    end,
    case {Target, Verdict} of
        {"v2", rolled_back} -> write_atomic(Failed, <<>>);
        _ -> delete_if_present(Failed)
    end.

write_atomic(Path, Data) ->
    Temp = Path ++ ".tmp",
    ok = file:write_file(Temp, Data, [sync]),
    file:rename(Temp, Path).

delete_if_present(Path) ->
    case file:delete(Path) of
        {error, enoent} -> ok;
        Result -> Result
    end.

sync_dir(Path) ->
    case os:find_executable("sync") of
        false ->
            {error, fsync_helper_unavailable};
        Sync ->
            Port = open_port(
                {spawn_executable, Sync},
                [{args, ["--file-system", Path]}, exit_status, use_stdio, stderr_to_stdout]
            ),
            receive
                {Port, {exit_status, 0}} -> ok;
                {Port, {exit_status, Status}} -> {error, {directory_sync_failed, Status}}
            after 5000 ->
                port_close(Port),
                {error, directory_sync_timeout}
            end
    end.
