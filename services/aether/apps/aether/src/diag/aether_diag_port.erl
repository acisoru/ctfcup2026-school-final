-module(aether_diag_port).
-include("aether_records.hrl").


-export([open/2, release/3, terminate_child/2, run_runner/6]).

-define(MAX_LINES, 8).
-define(MAX_LINE, 256).
-define(RESULT_PREFIX, "AETHER_RESULT ").
-define(ERROR_PREFIX, "AETHER_ERROR ").
-define(REQUEST_PREFIX, "AETHER_REQUEST ").

-spec open(file:filename(), list()) -> {port(), non_neg_integer()}.
open(Exec, Opts) ->
    Port = open_port({spawn_executable, Exec}, Opts),
    {os_pid, OsPid} = erlang:port_info(Port, os_pid),
    {Port, OsPid}.

-spec release(port(), non_neg_integer(), boolean()) -> ok.
release(Port, OsPid, Exited) ->
    case Exited of
        true -> ok;
        false -> terminate_child(Port, OsPid)
    end,
    try port_close(Port) catch _:_ -> ok end,
    flush_port(Port).

run_runner(Exec, Args, Dir, Env, DeadlineMs, ServerMon) ->
    {Port, OsPid} = open(Exec, [
        {args, Args},
        {cd, Dir},
        {env, Env},
        {line, ?MAX_LINE},
        binary,
        exit_status,
        stderr_to_stdout,
        hide,
        use_stdio
    ]),
    T = erlang:monotonic_time(millisecond) + DeadlineMs,
    {done, Result, Exited} = collect(Port, T, ServerMon, 0),
    release(Port, OsPid, Exited),
    Result.

collect(Port, T, ServerMon, Lines) ->
    Left = max(0, T - erlang:monotonic_time(millisecond)),
    receive
        {Port, {data, {eol, Line}}} ->
            case parse_line(Line) of
                {request, DispatchId} ->
                    Reply = broker_read(DispatchId),
                    port_command(Port, ["AETHER_BODY ", base64:encode(Reply), "\n"]),
                    collect(Port, T, ServerMon, Lines + 1);
                {ok, _} = Ok ->
                    collect_exit(Port, T, ServerMon, Ok);
                {error, _} = E ->
                    collect_exit(Port, T, ServerMon, E);
                ignore when Lines + 1 < ?MAX_LINES ->
                    collect(Port, T, ServerMon, Lines + 1);
                ignore ->
                    {done, {error, runtime_error}, false}
            end;
        {Port, {data, {noeol, _}}} ->
            {done, {error, output_too_large}, false};
        {Port, {exit_status, _}} ->
            {done, {error, runtime_error}, true};
        {'DOWN', ServerMon, process, _, _} ->
            {done, {error, runtime_error}, false}
    after Left ->
        {done, {error, timeout}, false}
    end.

collect_exit(Port, T, ServerMon, Res) ->
    Grace = min(max(0, T - erlang:monotonic_time(millisecond)), 1000),
    receive
        {Port, {exit_status, _}} -> {done, Res, true};
        {Port, {data, _}} -> collect_exit(Port, T, ServerMon, Res)
    after Grace ->
        {done, Res, false}
    end.

parse_line(<<?RESULT_PREFIX, Cat/binary>>) ->
    case Cat of
        <<"good">> -> {ok, good};
        <<"degraded">> -> {ok, degraded};
        <<"poor">> -> {ok, poor};
        _ -> {error, invalid_result}
    end;
parse_line(<<"AETHER_DISPATCH ", Encoded/binary>>) ->
    try base64:decode(Encoded) of
        Body when byte_size(Body) =< 65536 -> {ok, {dispatch, Body}};
        _ -> {error, output_too_large}
    catch
        _:_ -> {error, runtime_error}
    end;
parse_line(<<?REQUEST_PREFIX, Encoded/binary>>) ->
    try base64:decode(Encoded) of
        Id when byte_size(Id) > 0, byte_size(Id) =< 128 -> {request, Id};
        _ -> {error, runtime_error}
    catch
        _:_ -> {error, runtime_error}
    end;
parse_line(<<?ERROR_PREFIX, Code/binary>>) ->
    case Code of
        <<"rejected">> -> {error, rejected};
        <<"invalid_result">> -> {error, invalid_result};
        _ -> {error, runtime_error}
    end;
parse_line(_) ->
    ignore.

broker_read(DispatchId) ->
    case aether_store:get_dispatch(DispatchId) of
        {ok, #aether_dispatch{status = delivered, body = Body}} -> Body;
        _ -> <<>>
    end.

-spec terminate_child(port(), non_neg_integer()) -> ok.
terminate_child(Port, OsPid) ->
    case erlang:port_info(Port, os_pid) of
        undefined ->
            ok;
        _ ->
            receive
                {Port, {exit_status, _}} -> ok
            after 0 ->
                kill_os_process(OsPid),
                wait_exit(Port, erlang:monotonic_time(millisecond) + 2000)
            end
    end.

wait_exit(Port, Limit) ->
    Left = max(0, Limit - erlang:monotonic_time(millisecond)),
    receive
        {Port, {exit_status, _}} -> ok;
        {Port, {data, _}} when Left > 0 -> wait_exit(Port, Limit)
    after Left -> ok
    end.

flush_port(Port) ->
    receive
        {Port, _} -> flush_port(Port);
        {'EXIT', Port, _} -> flush_port(Port)
    after 0 -> ok
    end.

kill_os_process(OsPid) ->
    case os:find_executable("kill") of
        false ->
            logger:error("[aether_diag] kill executable not found~n"),
            ok;
        Kill ->
            P = open_port(
                {spawn_executable, Kill},
                [
                    {args, ["-KILL", integer_to_list(OsPid)]},
                    exit_status,
                    stderr_to_stdout,
                    hide
                ]
            ),
            receive
                {P, {exit_status, _}} -> ok
            after 2000 ->
                try port_close(P) catch _:_ -> ok end,
                ok
            end
    end.
