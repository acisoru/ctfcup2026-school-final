-module(aether_cell_handover).

-export([commit/3, retry_index/4]).

-include("aether_records.hrl").

-define(MAX_INDEX_RETRIES, 3).
-define(INDEX_RETRY_DELAY_MS, 500).

-spec commit(binary(), binary(), binary()) ->
    {ok, #aether_subscriber{}} | ok | {error, term()}.
commit(SubId, HandoverId, TargetCellId) ->
    case aether_store:commit_handover_atomic(HandoverId, SubId, TargetCellId) of
        {ok, #aether_subscriber{cell_id = CellId, revision = Revision} = UpdatedSub} ->
            update_index(SubId, CellId, Revision),
            {ok, UpdatedSub};
        already_committed ->
            ok;
        {error, not_found} ->
            {error, handover_not_found};
        {error, _} = Error ->
            Error
    end.

update_index(SubId, CellId, Revision) ->
    try aether_index:update(SubId, CellId, Revision) of
        ok ->
            ok;
        Other ->
            logger:warning("aether_cell: unexpected index update result: ~p~n", [Other]),
            schedule(SubId, CellId, Revision, 1)
    catch
        _:Reason ->
            logger:warning("aether_cell: index update failed (attempt 1): ~p~n", [Reason]),
            try aether_index:update(SubId, CellId, Revision) of
                ok ->
                    ok;
                Other2 ->
                    logger:warning(
                        "aether_cell: unexpected index update result (retry): ~p~n", [Other2]
                    ),
                    schedule(SubId, CellId, Revision, 2)
            catch
                _:Reason2 ->
                    logger:warning("aether_cell: index update failed (attempt 2): ~p~n", [Reason2]),
                    schedule(SubId, CellId, Revision, 2)
            end
    end.

schedule(SubId, CellId, Revision, RetryCount) ->
    erlang:send_after(
        ?INDEX_RETRY_DELAY_MS, self(), {retry_index, SubId, CellId, Revision, RetryCount}
    ).

-spec retry_index(binary(), binary(), integer(), pos_integer()) -> term().
retry_index(SubId, CellId, Revision, RetryCount) when RetryCount >= ?MAX_INDEX_RETRIES ->
    case aether_index:recover_from_store() of
        ok ->
            ok;
        {error, {_, {gen_server, call, _}} = Reason} ->
            logger:warning(
                "aether_cell: index recovery request failed for ~p: ~p", [SubId, Reason]
            ),
            erlang:send_after(1000, self(), {retry_index, SubId, CellId, Revision, RetryCount});
        {error, Reason} ->
            logger:warning(
                "aether_cell: index recovery failed for ~p after ~p retries: ~p~n",
                [SubId, RetryCount, Reason]
            )
    end;
retry_index(SubId, CellId, Revision, RetryCount) ->
    try aether_index:update(SubId, CellId, Revision) of
        ok -> ok;
        _Other -> schedule(SubId, CellId, Revision, RetryCount + 1)
    catch
        _:Reason ->
            logger:warning(
                "aether_cell: index update failed (bg retry ~p): ~p~n", [RetryCount, Reason]
            ),
            schedule(SubId, CellId, Revision, RetryCount + 1)
    end.
