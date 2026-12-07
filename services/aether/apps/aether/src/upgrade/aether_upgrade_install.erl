-module(aether_upgrade_install).

-export([run/0, return_to_v1/0]).
-ifdef(TEST).
-export([await_commit/3, await_commit/4]).
-endif.

-include("aether_records.hrl").

-define(TRANSITION, ?AETHER_UPGRADE_TRANSITION).
-define(STATUS, ?AETHER_UPGRADE_STATUS).
-define(RESUME_WINDOW_MS, 50).

run() -> run("v2", "v1").

return_to_v1() ->
    global:trans({{aether_upgrade, install}, self()}, fun() ->
        case {proplists:get_value(vsn, aether_cell:module_info(attributes)),
              persistent_term:get(?STATUS, null)} of
            {[2], complete} -> run("v1", "v2");
            _ -> failed
        end
    end).

run(Target, From) ->
    Deadline = erlang:monotonic_time(millisecond) + deadline_ms(),
    persistent_term:put(?STATUS, updating),
    persistent_term:put(?TRANSITION, preparing),
    Coordinator = self(),
    {Worker, Ref} = spawn_monitor(fun() -> perform(Coordinator, Deadline, Target, From) end),
    case await_admission(Worker, Ref, Deadline) of
        ok ->
            persistent_term:erase(?TRANSITION),
            persistent_term:put(?STATUS, complete),
            complete;
        Failure ->
            logger:notice("release transition ~p -> ~p failed: ~p", [From, Target, Failure]),
            persistent_term:put(?STATUS, failed),
            logger:error("Aether upgrade failed: ~p", [Failure]),
            spawn(fun() ->
                timer:sleep(25),
                init:stop(75)
            end),
            failed
    end.

await_admission(Worker, Ref, Deadline) ->
    receive
        {admit_commit, Worker, Cells, Target} ->
            case aether_upgrade:remaining(Deadline) of
                0 ->
                    cancel_prepare(Worker, Ref);
                _ ->
                    Worker ! {commit, self()},
                    await_commit(Worker, Ref, Cells, Target)
            end;
        {'DOWN', Ref, process, Worker, Reason} ->
            Reason
    after aether_upgrade:remaining(Deadline) ->
        cancel_prepare(Worker, Ref)
    end.

cancel_prepare(Worker, Ref) ->
    exit(Worker, kill),
    receive
        {'DOWN', Ref, process, Worker, _} -> timeout
    end.

-ifdef(TEST).
await_commit(Worker, Ref, Cells) -> await_commit(Worker, Ref, Cells, "v2").
-endif.

await_commit(Worker, Ref, Cells, Target) ->
    receive
        {committed, Worker} ->
            demonitor(Ref, [flush]),
            ok;
        {'DOWN', Ref, process, Worker, Reason} ->
            case recover_commit(Target, Reason) of
                committed -> resume_cells(Cells, erlang:monotonic_time(millisecond) + 30000);
                Failure -> Failure
            end
    end.

recover_commit(Target, Reason) ->
    try
        case aether_store:upgrade_phase(Target) of
            permanent ->
                ok = mnesia:sync_log(),
                committed;
            _ -> Reason
        end
    catch
        Class:ReadReason -> {commit_status_unavailable, {Class, ReadReason}}
    end.

perform(Coordinator, Deadline, Target, From) ->
    Dir = os:getenv("AETHER_RELEASES_DIR"),
    ok = aether_upgrade_journal:prepare(Dir, Target),
    Cells = [
        Pid
     || {_, Pid, worker, [aether_cell]} <-
            supervisor:which_children(aether_cell_sup),
        is_pid(Pid)
    ],
    aether_upgrade:each_live(Cells, fun(Pid) ->
        sys:suspend(Pid, aether_upgrade:remaining(Deadline))
    end),
    persistent_term:put(?TRANSITION, {suspended, Cells, Deadline}),
    Lib = filename:dirname(code:lib_dir(aether)),
    {ok, JsxVsn} = application:get_key(jsx, vsn),
    AppVsn = case Target of "v2" -> "0.2.0"; "v1" -> "0.1.0" end,
    ensure_unpacked(Dir, Target, AppVsn, Lib, JsxVsn),
    {ok, From, _} = release_handler:install_release(Target, [{error_action, restart}]),
    {migrated, Cells} = persistent_term:get(?TRANSITION),
    Coordinator ! {admit_commit, self(), Cells, Target},
    receive
        {commit, Coordinator} -> ok
    end,
    ok = release_handler:make_permanent(Target),
    ok = sync_file(filename:join(Dir, "start_erl.data")),
    ok = sync_file(filename:join(Dir, "RELEASES")),
    ok = aether_upgrade_journal:sync_dir(Dir),
    ok = aether_store:commit_upgrade(Target, From),
    ok = resume_cells(Cells, erlang:monotonic_time(millisecond) + 30000),
    Coordinator ! {committed, self()}.

ensure_unpacked(Dir, Target, AppVsn, Lib, JsxVsn) ->
    case lists:keyfind(Target, 2, release_handler:which_releases()) of
        false ->
            {ok, Target} = release_handler:set_unpacked(
                filename:join([Dir, Target, "aether.rel"]),
                [{aether, AppVsn, Lib}, {jsx, JsxVsn, Lib}]
            ),
            ok;
        _ ->
            ok
    end.

sync_file(Path) ->
    {ok, File} = file:open(Path, [read, write, raw, binary]),
    try
        file:sync(File)
    after
        file:close(File)
    end.

resume_cells(Cells, Deadline) ->
    case [Pid || Pid <- Cells, not resume(Pid), is_process_alive(Pid)] of
        [] ->
            ok;
        Blocked when Deadline =< 0 ->
            logger:error("resume timed out after committed release: ~p", [Blocked]),
            spawn(fun() -> init:stop(0) end),
            ok;
        Blocked ->
            timer:sleep(?RESUME_WINDOW_MS),
            resume_cells(Blocked, Deadline - erlang:monotonic_time(millisecond))
    end.

resume(Pid) ->
    try
        sys:resume(Pid, ?RESUME_WINDOW_MS) =:= ok
    catch
        exit:_ -> false
    end.

deadline_ms() ->
    Default = ?AETHER_UPGRADE_DEADLINE_MS,
    try list_to_integer(os:getenv("AETHER_UPGRADE_DEADLINE_MS", "")) of
        N when N > 0 -> min(N, 16#ffffffff);
        _ -> Default
    catch
        error:badarg -> Default
    end.
