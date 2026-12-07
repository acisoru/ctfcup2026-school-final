-module(aether_upgrade).

-export([install/1, transitioning/0, status/0, check_boot/0, maintenance_window/0]).
-export([require_suspended_cells/0, open_window/0, migrate_cells/0]).
-export([each_live/2, remaining/1]).

-include("aether_records.hrl").

-define(TRANSITION, ?AETHER_UPGRADE_TRANSITION).
-define(STATUS, ?AETHER_UPGRADE_STATUS).

-spec install(string()) -> complete | failed.
install("v2") ->
    {Coordinator, Ref} = spawn_monitor(fun() -> exit({result, install_v2()}) end),
    receive
        {'DOWN', Ref, process, Coordinator, {result, Result}} -> Result;
        {'DOWN', Ref, process, Coordinator, _} -> failed
    end;
install(_) ->
    failed.

install_v2() ->
    Lock = {{?MODULE, install}, self()},
    case
        os:getenv("AETHER_RELEASES_DIR") =/= false andalso
            global:set_lock(Lock, [node()], 0)
    of
        true ->
            try
                case {current_release(), status()} of
                    {"v1", Status} when Status =:= null; Status =:= complete ->
                        aether_upgrade_install:run();
                    {"v2", complete} -> complete;
                    _ -> failed
                end
            after
                global:del_lock(Lock, [node()])
            end;
        false ->
            failed
    end.

maintenance_window() ->
    spawn(fun() ->
        case install("v2") of
            complete ->
                aether_upgrade_install:return_to_v1();
            failed -> failed
        end
    end),
    ok.

transitioning() ->
    persistent_term:get(?TRANSITION, false) =/= false.

status() ->
    persistent_term:get(?STATUS, null).

check_boot() ->
    case os:getenv("AETHER_RELEASES_DIR") of
        false ->
            ok;
        Dir ->
            case filelib:is_file(filename:join(Dir, "upgrade.pending")) of
                true -> {error, interrupted_upgrade};
                false -> reconcile_boot(init:script_id())
            end
    end.

reconcile_boot({"aether", "v2"}) ->
    case aether_store:upgrade_phase("v2") of
        permanent -> persistent_term:put(?STATUS, complete);
        _ -> {error, inconsistent_release}
    end;
reconcile_boot({"aether", "v1"}) ->
    case {aether_store:upgrade_phase("v2"), os:getenv("AETHER_UPGRADE_FAILED")} of
        {rolled_back, _} -> persistent_term:put(?STATUS, failed);
        {Phase, Flag} when Phase =:= in_progress; Flag =:= "1" ->
            ok = aether_store:set_upgrade_phase("v2", rolled_back),
            persistent_term:put(?STATUS, failed);
        _ ->
            case aether_store:upgrade_phase("v1") of
                permanent -> persistent_term:put(?STATUS, complete);
                _ -> persistent_term:put(?STATUS, null)
            end
    end;
reconcile_boot(_) ->
    {error, inconsistent_release}.

each_live(Pids, Fun) ->
    lists:foreach(
        fun(Pid) ->
            ok =
                try
                    Fun(Pid)
                catch
                    Class:Reason:Stack ->
                        case is_process_alive(Pid) of
                            false -> ok;
                            true -> erlang:raise(Class, Reason, Stack)
                        end
                end
        end,
        Pids
    ).

require_suspended_cells() ->
    {suspended, _, _} = persistent_term:get(?TRANSITION),
    ok.

open_window() ->
    {suspended, Cells, Deadline} = persistent_term:get(?TRANSITION),
    Open = [Pid || Pid <- Cells, window_safe(Pid)],
    each_live(Open, fun(Pid) -> sys:resume(Pid, remaining(Deadline)) end),
    timer:sleep(250),
    each_live(Open, fun(Pid) -> sys:suspend(Pid, remaining(Deadline)) end).

window_safe(Pid) ->
    case process_info(Pid, messages) of
        {messages, Messages} -> lists:all(fun admits_window/1, Messages);
        undefined -> false
    end.

admits_window({'$gen_call', _, _}) -> true;
admits_window(_) -> false.

migrate_cells() ->
    {suspended, Cells, Deadline} = persistent_term:get(?TRANSITION),
    Result =
        try
            {OldVersion, NewVersion} = cell_migration(current_release()),
            each_live(Cells, fun(Pid) ->
                sys:change_code(Pid, aether_cell, OldVersion, NewVersion,
                                remaining(Deadline))
            end),
            {migrated, Cells}
        catch
            Class:Reason -> {migration_failed, Class, Reason}
        end,
    persistent_term:put(?TRANSITION, Result),
    ok.

current_release() ->
    case proplists:get_value(vsn, aether_cell:module_info(attributes)) of
        [2] -> "v2";
        _ -> "v1"
    end.

cell_migration("v1") -> {2, v1};
cell_migration("v2") -> {1, v2}.

remaining(Deadline) ->
    max(0, Deadline - erlang:monotonic_time(millisecond)).
