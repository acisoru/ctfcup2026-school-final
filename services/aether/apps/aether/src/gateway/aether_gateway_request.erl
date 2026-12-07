-module(aether_gateway_request).


-export([handle/2]).

-spec handle(binary(), term()) -> {ok, map()} | {error, atom()}.
handle(Op, Args) when is_map(Args) ->
    try
        aether_ops:handle(Op, maps:remove(<<"token">>, Args), session(Args))
    catch
        error:badarg ->
            {error, invalid_args};
        error:{badmatch, _} ->
            {error, invalid_args};
        error:badkey ->
            {error, invalid_args};
        Class:Reason:Stacktrace ->
            logger:warning(
                "Operation ~p failed: ~p:~p~nStacktrace: ~p~n",
                [Op, Class, Reason, Stacktrace]
            ),
            {error, internal_error}
    end;
handle(_Op, _Args) ->
    {error, invalid_args}.

session(#{<<"token">> := Token}) ->
    case aether_session:auth(Token) of
        {ok, Session} -> Session;
        {error, _} -> undefined
    end;
session(_Args) ->
    undefined.
