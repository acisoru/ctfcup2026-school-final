#!/usr/bin/env escript
main(_) ->
    Port = case os:getenv("AETHER_PORT") of false -> 6769; P -> list_to_integer(P) end,
    {ok, _} = application:ensure_all_started(ssl),
    ReqId = <<"healthcheck">>,
    Req = <<"{\"req_id\":\"healthcheck\",\"op\":\"network.status\",\"args\":{}}">>,
    case ssl:connect("127.0.0.1", Port, [binary, {active, false}, {verify, verify_none}], 5000) of
        {ok, S} ->
            ok = ssl:send(S, <<(byte_size(Req)):32, Req/binary>>),
            {ok, <<N:32>>} = ssl:recv(S, 4, 5000),
            {ok, Body} = ssl:recv(S, N, 5000),
            ssl:close(S),
            case {binary:match(Body, ReqId), binary:match(Body, <<"\"ok\"">>)} of
                {nomatch, _} -> halt(1);
                {_, nomatch} -> halt(1);
                _ -> halt(0)
            end;
        _ -> halt(1)
    end.
