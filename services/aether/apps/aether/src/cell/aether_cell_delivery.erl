-module(aether_cell_delivery).

-export([process/3, retry_forward/4]).

-include("aether_records.hrl").

-define(MAX_RETRIES, 3).
-define(RETRY_DELAY_MS, 100).

-spec process({binary(), integer(), non_neg_integer()}, binary(), list()) -> list().
process({DispatchId, RecipientRevision, Retries} = Entry, CellId, Queue0) ->
    Queue = lists:delete(Entry, Queue0),
    case aether_store:update_dispatch_delivered(DispatchId, CellId, RecipientRevision) of
        ok ->
            Queue;
        {error, stale} when Retries < ?MAX_RETRIES ->
            reroute(DispatchId, Retries + 1, CellId, Queue);
        {error, stale} ->
            logger:warning("aether_cell ~p: max retries exceeded for ~p~n", [CellId, DispatchId]),
            aether_store:update_dispatch_failed(DispatchId),
            Queue;
        {error, not_found} ->
            logger:warning("aether_cell ~p: dispatch not found ~p~n", [CellId, DispatchId]),
            Queue
    end.

reroute(DispatchId, Retries, CellId, Queue) ->
    case aether_store:get_dispatch(DispatchId) of
        {ok, #aether_dispatch{recipient_id = RecipientId}} ->
            case aether_store:get_subscriber(RecipientId) of
                {ok, #aether_subscriber{cell_id = CellId, revision = Revision}} ->
                    Entry = {DispatchId, Revision, Retries},
                    self() ! {retry_local, Entry},
                    Queue ++ [Entry];
                {ok, #aether_subscriber{cell_id = Target, revision = Revision}} ->
                    forward_or_retry({DispatchId, Revision, Retries}, Target, CellId, Queue);
                {error, not_found} ->
                    logger:warning(
                        "aether_cell ~p: recipient not found for ~p~n", [CellId, DispatchId]
                    ),
                    Queue
            end;
        {error, not_found} ->
            Queue
    end.

forward_or_retry({_, _, Retries} = Entry, Target, CellId, Queue) ->
    case forward(Target, Entry) of
        ok ->
            Queue;
        {error, cell_not_found} when Retries < ?MAX_RETRIES ->
            erlang:send_after(?RETRY_DELAY_MS, self(), {retry_forward, Entry, Target}),
            Queue ++ [Entry];
        {error, cell_not_found} ->
            give_up(Entry, Target, CellId, Queue)
    end.

-spec retry_forward(tuple(), binary(), binary(), list()) -> list().
retry_forward({DispatchId, Revision, Retries} = Entry, Target, CellId, Queue0) ->
    Queue = lists:delete(Entry, Queue0),
    case forward(Target, Entry) of
        ok ->
            Queue;
        {error, cell_not_found} when Retries < ?MAX_RETRIES ->
            Next = {DispatchId, Revision, Retries + 1},
            erlang:send_after(?RETRY_DELAY_MS, self(), {retry_forward, Next, Target}),
            Queue ++ [Next];
        {error, cell_not_found} ->
            give_up(Entry, Target, CellId, Queue)
    end.

give_up({DispatchId, _, _}, Target, CellId, Queue) ->
    logger:warning(
        "aether_cell ~p: forward to ~p failed, max retries for ~p~n",
        [CellId, Target, DispatchId]
    ),
    aether_store:update_dispatch_failed(DispatchId),
    Queue.

forward(CellId, {Id, Revision, Retries}) ->
    case aether_cell:lookup(CellId) of
        undefined -> {error, cell_not_found};
        Pid -> gen_server:cast(Pid, {deliver_retry, Id, Revision, Retries})
    end.
