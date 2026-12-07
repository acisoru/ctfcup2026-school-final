-module(aether_ops_dispatch).
-export([send/2, read/2]).


-include("aether_records.hrl").

send(Args, Session) ->
    RecipientId = maps:get(<<"recipient_id">>, Args, undefined),
    Body = maps:get(<<"body">>, Args, undefined),
    case {RecipientId, Body} of
        {undefined, _} ->
            {error, bad_request};
        {_, undefined} ->
            {error, bad_request};
        _ when not is_binary(RecipientId); not is_binary(Body) ->
            {error, bad_request};
        _ ->
            SenderId = maps:get(subscriber_id, Session),
            Now = erlang:system_time(second),

            Dispatch = #aether_dispatch{
                dispatch_id = undefined,
                sender_id = SenderId,
                recipient_id = RecipientId,
                recipient_revision = 0,
                body = Body,
                status = pending,
                created_at = Now,
                delivered_at = undefined
            },

            case aether_store:create_dispatch_atomic(Dispatch, RecipientId) of
                {ok, SavedDispatch, CellId} ->
                    DispatchId = SavedDispatch#aether_dispatch.dispatch_id,
                    Revision = SavedDispatch#aether_dispatch.recipient_revision,
                    aether_cell:deliver(CellId, DispatchId, Revision),
                    {ok, #{<<"dispatch_id">> => DispatchId, <<"status">> => <<"accepted">>}};
                {error, not_found} ->
                    {error, not_found};
                {error, id_exhausted} ->
                    {error, internal_error}
            end
    end.

read(Args, Session) ->
    DispatchId = maps:get(<<"dispatch_id">>, Args, undefined),
    case DispatchId of
        undefined ->
            {error, bad_request};
        _ when not is_binary(DispatchId) -> {error, bad_request};
        _ ->
            SubId = maps:get(subscriber_id, Session),
            case aether_store:get_dispatch(DispatchId) of
                {ok, #aether_dispatch{recipient_id = RecipientId}} ->
                    case aether_index:lookup(RecipientId) of
                        {ok, CellId} ->
                            case
                                aether_index:recovery_open() andalso
                                    aether_index:recovery_owner() =:= whereis(aether_index_owner)
                            of
                                true ->
                                    try
                                        aether_cell:read_dispatch(CellId, DispatchId, RecipientId)
                                    catch
                                        exit:_ -> {error, unavailable}
                                    end;
                                _ ->
                                    try
                                        aether_cell:read_dispatch(CellId, DispatchId, SubId)
                                    catch
                                        exit:_ -> {error, unavailable}
                                    end
                            end;
                        stale ->
                            {error, unavailable}
                    end;
                {error, not_found} ->
                    {error, not_found}
            end
    end.
