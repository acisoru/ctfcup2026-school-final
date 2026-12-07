-module(aether_app).
-behaviour(application).

-export([start/2, stop/1]).

start(_StartType, _StartArgs) ->
    ok = aether_store:init(),
    case aether_upgrade:check_boot() of
        ok -> start_service();
        Error -> stop_store(Error)
    end.

start_service() ->
    case aether_sup:start_link() of
        {ok, Pid} ->
            Port =
                case os:getenv("AETHER_PORT") of
                    false -> 6769;
                    P -> list_to_integer(P)
                end,
            logger:notice("Aether started on port ~p~n", [Port]),
            {ok, Pid};
        Error ->
            stop_store(Error)
    end.

stop(_State) ->
    aether_store:stop().

stop_store(Error) ->
    aether_store:stop(),
    Error.
