-module(aether_store_dispatch).


-export([create/3, random_id/0, mark_delivered/3, mark_failed/1]).

-include("aether_records.hrl").

-define(ID_ATTEMPTS, 32).

-spec create(#aether_dispatch{}, binary(), fun(() -> binary())) ->
    {ok, #aether_dispatch{}, binary()} | {error, not_found | id_exhausted}.
create(Dispatch, RecipientId, IdFun) when
    is_record(Dispatch, aether_dispatch), is_function(IdFun, 0)
->
    aether_store:sync_transaction(fun() ->
        case mnesia:read(aether_subscriber, RecipientId) of
            [#aether_subscriber{cell_id = CellId, revision = Revision}] ->
                case assign_id(Dispatch, IdFun, ?ID_ATTEMPTS) of
                    {ok, Identified} ->
                        Updated = Identified#aether_dispatch{recipient_revision = Revision},
                        mnesia:write(Updated),
                        {ok, Updated, CellId};
                    {error, _} = Err ->
                        Err
                end;
            [] ->
                {error, not_found}
        end
    end).

assign_id(#aether_dispatch{dispatch_id = undefined} = Dispatch, IdFun, Attempts) ->
    pick_id(Dispatch, IdFun, Attempts);
assign_id(Dispatch, _IdFun, _Attempts) ->
    {ok, Dispatch}.

pick_id(_Dispatch, _IdFun, 0) ->
    {error, id_exhausted};
pick_id(Dispatch, IdFun, Attempts) ->
    Id = IdFun(),
    case mnesia:read(aether_dispatch, Id, write) of
        [] -> {ok, Dispatch#aether_dispatch{dispatch_id = Id}};
        _ -> pick_id(Dispatch, IdFun, Attempts - 1)
    end.

-spec random_id() -> binary().
random_id() ->
    <<N:32>> = crypto:strong_rand_bytes(4),
    case N < 4000000000 of
        true -> integer_to_binary(N rem 1000000000 + 1);
        false -> random_id()
    end.

-spec mark_delivered(binary(), binary(), integer()) -> ok | {error, stale | not_found}.
mark_delivered(DispatchId, CellId, ExpectedRevision) when is_binary(DispatchId) ->
    aether_store:transaction(fun() ->
        case mnesia:read(aether_dispatch, DispatchId, write) of
            [#aether_dispatch{status = pending, recipient_id = RecipientId} = Dispatch] ->
                case mnesia:read(aether_subscriber, RecipientId) of
                    [#aether_subscriber{cell_id = CellId, revision = ExpectedRevision}] ->
                        mnesia:write(Dispatch#aether_dispatch{
                            status = delivered,
                            recipient_revision = ExpectedRevision,
                            delivered_at = erlang:system_time(second)
                        }),
                        ok;
                    _ ->
                        {error, stale}
                end;
            [_Done] ->
                ok;
            [] ->
                {error, not_found}
        end
    end).

-spec mark_failed(binary()) -> ok | {error, not_found}.
mark_failed(DispatchId) when is_binary(DispatchId) ->
    Now = erlang:system_time(second),
    aether_store:transaction(fun() ->
        case mnesia:read(aether_dispatch, DispatchId) of
            [#aether_dispatch{status = pending} = Dispatch] ->
                mnesia:write(Dispatch#aether_dispatch{status = failed, delivered_at = Now}),
                ok;
            [_Done] ->
                ok;
            [] ->
                {error, not_found}
        end
    end).
