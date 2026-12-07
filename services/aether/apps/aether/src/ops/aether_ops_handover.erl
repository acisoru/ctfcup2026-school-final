-module(aether_ops_handover).
-export([start/2, status/2]).


-include("aether_records.hrl").

start(Args, Session) ->
    TargetCell = maps:get(<<"target_cell_id">>, Args, undefined),
    IdempotencyKey = maps:get(<<"idempotency_key">>, Args, undefined),
    case
        is_binary(TargetCell) andalso byte_size(TargetCell) > 0 andalso
            is_binary(IdempotencyKey) andalso byte_size(IdempotencyKey) > 0
    of
        false ->
            {error, bad_request};
        true ->
            SubId = maps:get(subscriber_id, Session),
            case aether_store:get_handover_by_key(SubId, IdempotencyKey) of
                {ok, Existing} ->
                    replay(Existing, TargetCell);
                {error, not_found} ->
                    start_handover(SubId, TargetCell, IdempotencyKey)
            end
    end.

status(Args, Session) ->
    HandoverId = maps:get(<<"handover_id">>, Args, undefined),
    case HandoverId of
        undefined ->
            {error, bad_request};
        _ when not is_binary(HandoverId) -> {error, bad_request};
        _ ->
            SubId = maps:get(subscriber_id, Session),
            case aether_store:get_handover(HandoverId) of
                {ok, Handover} ->
                    case Handover#aether_handover.subscriber_id =:= SubId of
                        true ->
                            Base = #{
                                <<"handover_id">> => HandoverId,
                                <<"status">> => atom_to_binary(Handover#aether_handover.status)
                            },
                            case Handover#aether_handover.status of
                                committed ->
                                    {ok, Base#{
                                        <<"cell_id">> => Handover#aether_handover.target_cell_id
                                    }};
                                _ ->
                                    {ok, Base}
                            end;
                        false ->
                            {error, not_found}
                    end;
                {error, not_found} ->
                    {error, not_found}
            end
    end.

handover_accepted(#aether_handover{handover_id = Id}) ->
    {ok, #{<<"handover_id">> => Id, <<"status">> => <<"accepted">>}}.

replay(#aether_handover{target_cell_id = T} = H, T) -> handover_accepted(H);
replay(_, _) -> {error, conflict}.

start_handover(SubId, TargetCell, Key) ->
    case aether_store:get_subscriber(SubId) of
        {error, not_found} ->
            {error, internal_error};
        {ok, #aether_subscriber{cell_id = TargetCell}} ->
            {error, conflict};
        {ok, #aether_subscriber{cell_id = Source}} ->
            Known =
                lists:member(TargetCell, aether_cell_sup:default_cells()) orelse
                    aether_cell:lookup(TargetCell) =/= undefined,
            Alive = aether_cell:lookup(TargetCell) =/= undefined,
            case Known of
                false ->
                    {error, not_found};
                true when Alive =:= false -> {error, unavailable};
                true ->
                    Handover = #aether_handover{
                        handover_id = generate_id(<<"ho_">>),
                        subscriber_id = SubId,
                        source_cell_id = Source,
                        target_cell_id = TargetCell,
                        idempotency_key = Key,
                        status = pending,
                        created_at = erlang:system_time(second),
                        completed_at = undefined
                    },
                    case aether_store:create_handover_atomic(Handover) of
                        {ok, existing, Ex} ->
                            replay(Ex, TargetCell);
                        {error, active_handover} ->
                            {error, conflict};
                        {ok, created, Created} ->
                            Id = Created#aether_handover.handover_id,
                            case aether_cell:queue_handover(TargetCell, SubId, Id) of
                                ok ->
                                    handover_accepted(Created);
                                {error, cell_not_found} ->
                                    _ = aether_store:update_handover_failed(Id),
                                    {error, unavailable}
                            end
                    end
            end
    end.

generate_id(Prefix) ->
    Bytes = crypto:strong_rand_bytes(12),
    <<Prefix/binary, (base64:encode(Bytes, #{padding => false}))/binary>>.
