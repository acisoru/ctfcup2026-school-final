-module(aether_store_handover).


-export([get_by_key/2, create/1, commit/3, mark_failed/1, pending_work/1]).

-include("aether_records.hrl").

-spec get_by_key(binary(), binary()) -> {ok, #aether_handover{}} | {error, not_found}.
get_by_key(SubId, IdempotencyKey) when is_binary(SubId), is_binary(IdempotencyKey) ->
    Pattern = #aether_handover{subscriber_id = SubId, idempotency_key = IdempotencyKey, _ = '_'},
    case mnesia:transaction(fun() -> mnesia:match_object(Pattern) end) of
        {atomic, [Handover | _]} -> {ok, Handover};
        {atomic, []} -> {error, not_found}
    end.

-spec create(#aether_handover{}) ->
    {ok, created, #aether_handover{}}
    | {ok, existing, #aether_handover{}}
    | {error, active_handover}.
create(#aether_handover{subscriber_id = SubId, idempotency_key = Key} = Handover) ->
    Result = aether_store:sync_transaction(fun() ->
        mnesia:write_lock_table(aether_handover),
        Existing = mnesia:index_read(aether_handover, SubId, #aether_handover.subscriber_id),
        case [H || H <- Existing, H#aether_handover.idempotency_key =:= Key] of
            [Found | _] ->
                {existing, Found};
            [] ->
                Now = erlang:system_time(second),
                case [H || H <- Existing, active(H, Now)] of
                    [] ->
                        mnesia:write(Handover),
                        {created, Handover};
                    _ ->
                        active_handover
                end
        end
    end),
    case Result of
        active_handover ->
            {error, active_handover};
        {created, H} ->
            ok = mnesia:sync_log(),
            {ok, created, H};
        {existing, H} ->
            {ok, existing, H}
    end.

active(#aether_handover{status = pending, created_at = CreatedAt}, Now) ->
    not expired(CreatedAt, Now);
active(_, _Now) ->
    false.

expired(CreatedAt, Now) ->
    Now - CreatedAt >= ?AETHER_UPGRADE_DEADLINE_MS div 1000.

-spec commit(binary(), binary(), binary()) ->
    {ok, #aether_subscriber{}}
    | already_committed
    | {error, not_found | not_pending | subscriber_not_found}.
commit(HandoverId, SubId, TargetCellId) ->
    aether_store:transaction(fun() ->
        case mnesia:read(aether_handover, HandoverId, write) of
            [
                #aether_handover{
                    status = pending, subscriber_id = SubId, target_cell_id = TargetCellId
                } = Handover
            ] ->
                Subs = mnesia:read(aether_subscriber, SubId, write),
                Now = erlang:system_time(second),
                commit_locked(Handover, Subs, TargetCellId, Now);
            [#aether_handover{status = committed}] ->
                already_committed;
            [_Handover] ->
                {error, not_pending};
            [] ->
                {error, not_found}
        end
    end).

commit_locked(#aether_handover{created_at = CreatedAt} = Handover, Subs, TargetCellId, Now) ->
    case {expired(CreatedAt, Now), Subs} of
        {true, _} ->
            mnesia:write(Handover#aether_handover{status = failed, completed_at = Now}),
            {error, not_pending};
        {false, []} ->
            mnesia:write(Handover#aether_handover{status = failed, completed_at = Now}),
            {error, subscriber_not_found};
        {false, [#aether_subscriber{revision = Revision} = Sub]} ->
            UpdatedSub = Sub#aether_subscriber{cell_id = TargetCellId, revision = Revision + 1},
            mnesia:write(UpdatedSub),
            mnesia:write(Handover#aether_handover{status = committed, completed_at = Now}),
            {ok, UpdatedSub}
    end.

-spec mark_failed(binary()) -> ok | {error, not_found | already_completed}.
mark_failed(HandoverId) when is_binary(HandoverId) ->
    Now = erlang:system_time(second),
    aether_store:transaction(fun() ->
        case mnesia:read(aether_handover, HandoverId) of
            [#aether_handover{status = pending} = Handover] ->
                mnesia:write(Handover#aether_handover{status = failed, completed_at = Now}),
                ok;
            [_Handover] ->
                {error, already_completed};
            [] ->
                {error, not_found}
        end
    end).

pending_work(CellId) ->
    mnesia:transaction(fun() ->
        Handovers = mnesia:match_object(#aether_handover{
            status = pending, target_cell_id = CellId, _ = '_'
        }),
        Dispatches = mnesia:match_object(#aether_dispatch{status = pending, _ = '_'}),
        Deliveries = [
            {Id, BoundCell, Revision}
         || #aether_dispatch{
                dispatch_id = Id,
                recipient_id = Recipient,
                recipient_revision = OldRevision
            } <- Dispatches,
            #aether_subscriber{cell_id = BoundCell, revision = Revision} <-
                mnesia:read(aether_subscriber, Recipient),
            BoundCell =:= CellId orelse Revision =/= OldRevision
        ],
        {lists:keysort(#aether_handover.created_at, Handovers), Deliveries}
    end).
