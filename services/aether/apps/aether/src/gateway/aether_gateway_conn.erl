-module(aether_gateway_conn).


-export([accept_loop/3]).

-define(MAX_FRAME_SIZE, 10485760).
-define(IDLE_TIMEOUT, 900000).
-define(HANDSHAKE_TIMEOUT, 5000).

-spec accept_loop(ssl:sslsocket(), pos_integer(), atomics:atomics_ref()) -> ok.
accept_loop(ListenSocket, MaxConns, ConnCounter) ->
    case ssl:transport_accept(ListenSocket) of
        {ok, Socket} ->
            case atomics:get(ConnCounter, 1) >= MaxConns of
                true -> ssl:close(Socket);
                false -> handshake(Socket, ConnCounter)
            end,
            accept_loop(ListenSocket, MaxConns, ConnCounter);
        {error, closed} ->
            ok;
        {error, Reason} ->
            logger:warning("Accept failed: ~p~n", [Reason]),
            accept_loop(ListenSocket, MaxConns, ConnCounter)
    end.

handshake(Socket, ConnCounter) ->
    Timeout = application:get_env(aether, handshake_timeout_ms, ?HANDSHAKE_TIMEOUT),
    case ssl:handshake(Socket, Timeout) of
        {ok, SslSocket} ->
            atomics:add(ConnCounter, 1, 1),
            Client = spawn(fun() ->
                receive
                    socket_ready -> ok
                end,
                client_loop(SslSocket, <<>>, ConnCounter)
            end),
            ok = ssl:controlling_process(SslSocket, Client),
            Client ! socket_ready;
        {error, Reason} ->
            logger:warning("TLS handshake failed: ~p~n", [Reason]),
            try ssl:close(Socket) catch _:_ -> ok end
    end.

client_loop(Socket, Buffer, ConnCounter) ->
    ssl:setopts(Socket, [{active, once}]),
    receive
        {ssl, Socket, Data} ->
            case process_frames(Socket, <<Buffer/binary, Data/binary>>) of
                {ok, Remaining} ->
                    client_loop(Socket, Remaining, ConnCounter);
                {error, _Reason} ->
                    atomics:sub(ConnCounter, 1, 1),
                    ssl:close(Socket)
            end;
        {ssl_closed, Socket} ->
            atomics:sub(ConnCounter, 1, 1),
            ok;
        {ssl_error, Socket, _Reason} ->
            atomics:sub(ConnCounter, 1, 1),
            ssl:close(Socket)
    after ?IDLE_TIMEOUT ->
        atomics:sub(ConnCounter, 1, 1),
        ssl:close(Socket)
    end.

process_frames(Socket, Buffer) ->
    case aether_proto:decode(Buffer, ?MAX_FRAME_SIZE) of
        {ok, Op, Args, ReqId, Rest} ->
            Response = aether_gateway_request:handle(Op, Args),
            case ssl:send(Socket, aether_proto:encode(ReqId, Response)) of
                ok ->
                    after_reply(Response),
                    process_frames(Socket, Rest);
                {error, Reason} ->
                    {error, Reason}
            end;
        {incomplete, _} ->
            {ok, Buffer};
        {error, Reason} ->
            {error, Reason}
    end.

after_reply({ok, #{<<"restart_index">> := true}}) ->
    case whereis(aether_index_owner) of
        Pid when is_pid(Pid) -> exit(Pid, kill);
        undefined -> ok
    end;
after_reply(_Response) ->
    ok.
