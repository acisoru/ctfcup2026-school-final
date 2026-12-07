-module(aether_diag_runtime).
-behaviour(gen_server).


-export([start_link/0, execute_beam/3, stats/0]).

-ifdef(TEST).
-export([execute_beam/2]).
-endif.
-export([init/1, handle_call/3, handle_cast/2, handle_info/2]).

-define(SERVER, ?MODULE).
-define(VALIDATOR_BUDGET_MS, 6000).
-define(MAX_RUNNING, 4).
-define(MAX_QUEUE, 32).
-define(QUEUE_TIMEOUT_MS, 15000).
-define(RUNNER_MOD, aether_diag_runner).

-record(st, {running = #{}, queue = queue:new(), max_running = 0}).


start_link() ->
    gen_server:start_link({local, ?SERVER}, ?MODULE, [], []).

-ifdef(TEST).
-spec execute_beam(binary(), [non_neg_integer()]) -> {ok, atom()} | {error, atom()}.
execute_beam(Beam, Sample) ->
    execute_beam(Beam, Sample, none).
-endif.

-spec execute_beam(binary(), [non_neg_integer()], none | fun(() -> term())) ->
    {ok, atom()} | {error, atom()}.
execute_beam(Beam, Sample, Check) when is_binary(Beam), is_list(Sample) ->
    CallTimeout =
        ?QUEUE_TIMEOUT_MS + ?VALIDATOR_BUDGET_MS + 2 * aether_diag_sandbox:deadline_ms() + 5000,
    try
        gen_server:call(?SERVER, {run, Beam, Sample, deadline_now(), Check}, CallTimeout)
    catch
        _:_ -> {error, runtime_error}
    end.

stats() ->
    gen_server:call(?SERVER, stats).


init([]) ->
    try aether_diag_scratch:sweep_stale(aether_diag_scratch:tmp_base()) catch _:_ -> ok end,
    {ok, #st{}}.

handle_call({run, Beam, Sample, Expiry, Check}, From, St) ->
    enqueue({From, Beam, Sample, Expiry, Check}, St);
handle_call(stats, _From, #st{running = R, queue = Q, max_running = M} = St) ->
    {reply, #{running => map_size(R), queued => queue:len(Q), max_running => M}, St};
handle_call(_, _From, St) ->
    {reply, {error, bad_request}, St}.

handle_cast(_, St) -> {noreply, St}.

handle_info({'DOWN', Mon, process, _Pid, Reason}, #st{running = R} = St) ->
    case maps:take(Mon, R) of
        {From, R1} ->
            case Reason of
                {job_result, Result} -> gen_server:reply(From, Result);
                _ -> gen_server:reply(From, {error, runtime_error})
            end,
            {noreply, dispatch(St#st{running = R1})};
        error ->
            {noreply, St}
    end;
handle_info(_, St) ->
    {noreply, St}.


enqueue(Job, #st{running = R, queue = Q} = St) ->
    case map_size(R) < ?MAX_RUNNING andalso queue:is_empty(Q) of
        true ->
            {noreply, start_job(Job, St)};
        false ->
            case queue:len(Q) < ?MAX_QUEUE of
                true -> {noreply, St#st{queue = queue:in(Job, Q)}};
                false -> {reply, {error, overloaded}, St}
            end
    end.

dispatch(#st{running = R, queue = Q} = St) when map_size(R) < ?MAX_RUNNING ->
    case queue:out(Q) of
        {{value, {{CallerPid, _} = From, _, _, Expiry, _} = Job}, Q1} ->
            case erlang:monotonic_time(millisecond) > Expiry of
                true ->
                    gen_server:reply(From, {error, queue_timeout}),
                    dispatch(St#st{queue = Q1});
                false ->
                    case is_process_alive(CallerPid) of
                        false -> dispatch(St#st{queue = Q1});
                        true -> dispatch(start_job(Job, St#st{queue = Q1}))
                    end
            end;
        {empty, _} ->
            St
    end;
dispatch(St) ->
    St.

start_job({From, Beam, Sample, _Expiry, Check}, #st{running = R, max_running = M} = St) ->
    Server = self(),
    {_Pid, Mon} = spawn_monitor(fun() ->
        exit({job_result, run_job(Server, Beam, Sample, Check)})
    end),
    R1 = R#{Mon => From},
    St#st{running = R1, max_running = max(M, map_size(R1))}.

deadline_now() ->
    erlang:monotonic_time(millisecond) + ?QUEUE_TIMEOUT_MS.


run_job(Server, Beam, Sample, Check) ->
    process_flag(trap_exit, true),
    ServerMon = erlang:monitor(process, Server),
    case run_check(Check) of
        accept ->
            run_sandboxed(Beam, Sample, ServerMon);
        _ ->
            {error, rejected}
    end.

run_check(none) ->
    accept;
run_check(Fun) when is_function(Fun, 0) ->
    try
        Fun()
    catch
        Class:Reason ->
            logger:warning("[aether_diag] check failed: ~p:~p~n", [Class, Reason]),
            {error, check_failed}
    end.

run_sandboxed(Beam, Sample, ServerMon) ->
    try aether_diag_scratch:make_tmp_dir() of
        Dir ->
            try
                run_in_dir(Dir, Beam, Sample, ServerMon)
            catch
                Class:Reason ->
                    logger:warning(
                        "[aether_diag] runner failed: ~p:~p~n",
                        [Class, Reason]
                    ),
                    {error, runtime_error}
            after
                aether_diag_scratch:remove_dir(Dir)
            end
    catch
        _:_ -> {error, runtime_error}
    end.

run_in_dir(Dir, Beam, Sample, ServerMon) ->
    Deadline = aether_diag_sandbox:deadline_ms(),
    case aether_diag_sandbox:erl_path() of
        {error, _} = Err ->
            logger:error("[aether_diag] erl executable not found~n"),
            Err;
        {ok, Erl} ->
            ErlArgs = aether_diag_sandbox:runner_args(Deadline, Sample),
            case aether_diag_sandbox:sandbox_cmd(Dir, Erl, ErlArgs) of
                {error, _} = Err ->
                    Err;
                {ok, Exec, Args} ->
                    ok = file:write_file(filename:join(Dir, "participant.beam"), Beam),
                    ok = copy_runner(Dir),
                    aether_diag_port:run_runner(
                        Exec, Args, Dir, aether_diag_sandbox:host_env(), Deadline, ServerMon
                    )
            end
    end.

copy_runner(Dir) ->
    case code:which(?RUNNER_MOD) of
        Path when is_list(Path) ->
            {ok, Bin} = file:read_file(Path),
            file:write_file(filename:join(Dir, atom_to_list(?RUNNER_MOD) ++ ".beam"), Bin);
        _ ->
            {error, runner_not_found}
    end.
