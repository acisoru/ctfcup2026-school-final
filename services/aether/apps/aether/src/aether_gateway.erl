-module(aether_gateway).
-behaviour(gen_server).


-export([start/3]).

-export([init/1, handle_call/3, handle_cast/2, handle_info/2, terminate/2]).

-define(SERVER, ?MODULE).

-define(DEFAULT_MAX_CONNS, 256).
-define(MAX_ACCEPTOR_RESTARTS, 5).
-define(ACCEPTOR_RESTART_WINDOW, 10).
-define(CONN_COUNTER_KEY, aether_conn_counter).

-record(state, {
    listen_socket :: ssl:sslsocket() | undefined,
    port :: non_neg_integer(),
    cert_file :: string(),
    key_file :: string(),
    max_conns :: non_neg_integer(),
    conn_counter :: atomics:atomics_ref() | undefined,
    acceptor :: pid() | undefined,
    acceptor_restarts = [] :: [integer()]
}).


-spec start(non_neg_integer(), string(), string()) -> {ok, pid()} | ignore | {error, term()}.
start(Port, CertFile, KeyFile) ->
    gen_server:start_link({local, ?SERVER}, ?MODULE, [Port, CertFile, KeyFile], []).


init([Port, CertFile, KeyFile]) ->
    process_flag(trap_exit, true),
    MaxConns = get_max_conns(),
    State = #state{
        port = Port,
        cert_file = CertFile,
        key_file = KeyFile,
        max_conns = MaxConns
    },
    case start_listener(State) of
        {ok, NewState} ->
            {ok, NewState};
        {error, Reason} ->
            {stop, Reason}
    end.

handle_call(acceptor, _From, #state{acceptor = Pid} = State) ->
    {reply, Pid, State};
handle_call(listen_port, _From, #state{listen_socket = Socket} = State) ->
    {reply, ssl:sockname(Socket), State};
handle_call(_Request, _From, State) ->
    {reply, ok, State}.

handle_cast(_Msg, State) ->
    {noreply, State}.

handle_info({'EXIT', Pid, Reason}, #state{acceptor = Pid} = State) ->
    restart_acceptor(Reason, State#state{acceptor = undefined});
handle_info(_Info, State) ->
    {noreply, State}.

terminate(_Reason, #state{listen_socket = ListenSocket}) ->
    case ListenSocket of
        undefined -> ok;
        _ -> ssl:close(ListenSocket)
    end,
    ok.


get_or_create_conn_counter() ->
    case persistent_term:get(?CONN_COUNTER_KEY, undefined) of
        undefined ->
            Counter = atomics:new(1, [{signed, false}]),
            atomics:put(Counter, 1, 0),
            persistent_term:put(?CONN_COUNTER_KEY, Counter),
            Counter;
        Counter ->
            Counter
    end.

start_listener(#state{port = Port, cert_file = CertFile, key_file = KeyFile} = State) ->
    TlsOpts = aether_tls:server_options(CertFile, KeyFile),
    TcpOpts = [
        binary,
        {packet, raw},
        {active, false},
        {reuseaddr, true},
        {backlog, 128}
    ],
    case ssl:listen(Port, TcpOpts ++ TlsOpts) of
        {ok, ListenSocket} ->
            ConnCounter = get_or_create_conn_counter(),
            NewState = State#state{listen_socket = ListenSocket, conn_counter = ConnCounter},
            {ok, spawn_acceptor(NewState)};
        {error, Reason} ->
            {error, Reason}
    end.

spawn_acceptor(
    #state{
        listen_socket = Listen,
        max_conns = MaxConns,
        conn_counter = Counter
    } = State
) ->
    Pid = spawn_link(aether_gateway_conn, accept_loop, [Listen, MaxConns, Counter]),
    State#state{acceptor = Pid}.

restart_acceptor(normal, State) ->
    {stop, {shutdown, listener_closed}, State};
restart_acceptor(Reason, #state{acceptor_restarts = Past} = State) ->
    Now = erlang:monotonic_time(second),
    Recent = [T || T <- Past, Now - T < ?ACCEPTOR_RESTART_WINDOW],
    case length(Recent) >= ?MAX_ACCEPTOR_RESTARTS of
        true ->
            {stop, {acceptor_failed, Reason}, State};
        false ->
            logger:warning("Acceptor exited (~p); restarting~n", [Reason]),
            {noreply, spawn_acceptor(State#state{acceptor_restarts = [Now | Recent]})}
    end.

get_max_conns() ->
    case os:getenv("AETHER_MAX_CONNS") of
        false ->
            ?DEFAULT_MAX_CONNS;
        Val ->
            try list_to_integer(Val) of
                N when N > 0 -> N;
                _ -> ?DEFAULT_MAX_CONNS
            catch
                _:_ -> ?DEFAULT_MAX_CONNS
            end
    end.
