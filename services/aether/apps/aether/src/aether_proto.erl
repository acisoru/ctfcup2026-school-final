-module(aether_proto).
-export([decode/1, decode/2, encode/2]).


-define(VALID_OPS, [
    <<"account.create">>,
    <<"session.create">>,
    <<"network.status">>,
    <<"network.maintenance">>,
    <<"network.index_restart">>,
    <<"subscriber.me">>,
    <<"handover.start">>,
    <<"handover.status">>,
    <<"dispatch.send">>,
    <<"dispatch.read">>,
    <<"diagnostic.run">>
]).

-define(DEFAULT_MAX_FRAME_SIZE, 10485760).

-spec decode(binary()) ->
    {ok, binary(), map(), binary(), binary()}
    | {incomplete, binary()}
    | {error, term()}.
decode(Bin) ->
    decode(Bin, ?DEFAULT_MAX_FRAME_SIZE).

-spec decode(binary(), non_neg_integer()) ->
    {ok, binary(), map(), binary(), binary()}
    | {incomplete, binary()}
    | {error, term()}.
decode(<<Len:32/big, _Rest/binary>>, MaxFrameSize) when Len > MaxFrameSize ->
    {error, frame_too_large};
decode(<<Len:32/big, Rest/binary>>, _MaxFrameSize) when byte_size(Rest) >= Len ->
    <<JsonBin:Len/binary, Remaining/binary>> = Rest,
    try jsx:decode(JsonBin, [return_maps]) of
        Map when is_map(Map) ->
            case validate_request(Map) of
                {ok, Op, Args, ReqId} ->
                    {ok, Op, Args, ReqId, Remaining};
                {error, _} = Err ->
                    Err
            end;
        _ ->
            logger:warning("Decode failed: JSON did not parse to map~n"),
            {error, invalid_json}
    catch
        _:_ ->
            logger:warning("Decode failed: invalid JSON~n"),
            {error, invalid_json}
    end;
decode(<<_Len:32/big, _Rest/binary>> = Bin, _MaxFrameSize) ->
    {incomplete, Bin};
decode(Bin, _MaxFrameSize) when byte_size(Bin) < 4 ->
    {incomplete, Bin}.

-spec validate_request(map()) -> {ok, binary(), map(), binary()} | {error, term()}.
validate_request(Map) ->
    case
        {
            maps:get(<<"req_id">>, Map, undefined),
            maps:get(<<"op">>, Map, undefined),
            maps:get(<<"args">>, Map, #{})
        }
    of
        {undefined, _, _} ->
            {error, missing_req_id};
        {_, undefined, _} ->
            {error, missing_op};
        {ReqId, Op, Args} when is_binary(ReqId), is_binary(Op) ->
            case lists:member(Op, ?VALID_OPS) of
                true ->
                    {ok, Op, Args, ReqId};
                false ->
                    {error, {unknown_op, Op}}
            end;
        _ ->
            {error, invalid_request}
    end.

-spec encode(binary(), {ok, map()} | {error, atom()}) -> binary().
encode(ReqId, {ok, ResultMap}) when is_map(ResultMap) ->
    Response = ResultMap#{
        <<"req_id">> => ReqId,
        <<"result">> => <<"ok">>
    },
    JsonBin = jsx:encode(Response),
    <<(byte_size(JsonBin)):32/big, JsonBin/binary>>;
encode(ReqId, {error, Reason}) when is_atom(Reason) ->
    Response = #{
        <<"req_id">> => ReqId,
        <<"result">> => <<"error">>,
        <<"error">> => atom_to_binary(Reason, utf8)
    },
    JsonBin = jsx:encode(Response),
    <<(byte_size(JsonBin)):32/big, JsonBin/binary>>.
