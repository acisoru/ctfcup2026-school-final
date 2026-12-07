-module(aether_store_cleanup).


-export([start_link/0, run/0]).

-include("aether_records.hrl").

-define(DEFAULT_RETENTION_SECONDS, 1800).
-define(INTERVAL_MS, 300000).
-define(BATCH_SIZE, 100).

-spec start_link() -> {ok, pid()}.
start_link() ->
    {ok, spawn_link(fun loop/0)}.

loop() ->
    receive
        stop -> ok
    after ?INTERVAL_MS ->
        try
            run()
        catch
            Class:Reason:Stack ->
                logger:warning(
                    "aether_store: cleanup_old_records failed: ~p:~p~nStacktrace: ~p~n",
                    [Class, Reason, Stack]
                )
        end,
        loop()
    end.

-spec run() -> ok.
run() ->
    Cutoff = erlang:system_time(second) - retention_seconds(),
    delete_in_batches(aether_dispatch, old_keys(dispatch_pattern(), Cutoff)),
    delete_in_batches(aether_handover, old_keys(handover_pattern(), Cutoff)),
    ok.

dispatch_pattern() ->
    #aether_dispatch{dispatch_id = '$1', delivered_at = '$2', created_at = '$3', _ = '_'}.

handover_pattern() ->
    #aether_handover{handover_id = '$1', completed_at = '$2', created_at = '$3', _ = '_'}.

old_keys(Pattern, Cutoff) ->
    Guard =
        {'orelse', {'andalso', {'=/=', '$2', undefined}, {'<', '$2', Cutoff}},
            {'andalso', {'==', '$2', undefined}, {'<', '$3', Cutoff}}},
    mnesia:dirty_select(element(1, Pattern), [{Pattern, [Guard], ['$1']}]).

delete_in_batches(_Table, []) ->
    ok;
delete_in_batches(Table, Keys) ->
    {Batch, Rest} =
        case length(Keys) =< ?BATCH_SIZE of
            true -> {Keys, []};
            false -> lists:split(?BATCH_SIZE, Keys)
        end,
    {atomic, _} = mnesia:transaction(fun() ->
        lists:foreach(fun(Key) -> mnesia:delete({Table, Key}) end, Batch)
    end),
    delete_in_batches(Table, Rest).

retention_seconds() ->
    case os:getenv("AETHER_FLAG_RETENTION_SECONDS") of
        false ->
            ?DEFAULT_RETENTION_SECONDS;
        Val ->
            try list_to_integer(Val) of
                N when N > 0 -> N;
                _ -> ?DEFAULT_RETENTION_SECONDS
            catch
                _:_ -> ?DEFAULT_RETENTION_SECONDS
            end
    end.
