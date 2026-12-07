-module(aether_cell).
-behaviour(gen_server).

-export([start_link/1]).
-export([deliver/3, get_state/1, lookup/1, read_dispatch/3]).
-export([queue_handover/3, commit_handover/3]).

-export([
    init/1,
    handle_call/3,
    handle_cast/2,
    handle_continue/2,
    handle_info/2,
    terminate/2,
    code_change/3
]).

-include("aether_records.hrl").

-ifndef(AETHER_CELL_VERSION).
-define(AETHER_CELL_VERSION, 1).
-endif.
-vsn(?AETHER_CELL_VERSION).

-record(state, {
    cell_id :: binary(),
    version = 1 :: integer() | waiting,
    queue = [] :: list()
}).


-spec start_link(binary()) -> {ok, pid()} | ignore | {error, term()}.
start_link(CellId) when is_binary(CellId) ->
    gen_server:start_link({via, aether_cell_registry, CellId}, ?MODULE, CellId, []).

-spec deliver(binary(), binary(), integer()) -> ok | {error, cell_not_found}.
deliver(CellId, DispatchId, RecipientRevision) when is_binary(CellId), is_binary(DispatchId) ->
    case lookup(CellId) of
        undefined ->
            {error, cell_not_found};
        Pid ->
            gen_server:cast(Pid, {deliver, DispatchId, RecipientRevision}),
            ok
    end.

-spec get_state(binary()) -> {ok, map()} | {error, cell_not_found}.
get_state(CellId) when is_binary(CellId) ->
    case lookup(CellId) of
        undefined ->
            {error, cell_not_found};
        Pid ->
            gen_server:call(Pid, get_state)
    end.

-spec lookup(binary()) -> pid() | undefined.
lookup(CellId) when is_binary(CellId) ->
    aether_cell_registry:whereis_name(CellId).

-spec queue_handover(binary(), binary(), binary()) -> ok | {error, cell_not_found}.
queue_handover(CellId, SubId, HandoverId) ->
    case lookup(CellId) of
        undefined -> {error, cell_not_found};
        Pid -> gen_server:cast(Pid, {commit_handover, SubId, HandoverId})
    end.

read_dispatch(CellId, DispatchId, Caller) ->
    case lookup(CellId) of
        undefined -> {error, unavailable};
        Pid -> gen_server:call(Pid, {read_dispatch, DispatchId, Caller}, 5000)
    end.

-spec commit_handover(binary(), binary(), binary()) -> ok | {error, term()}.
commit_handover(CellId, SubId, HandoverId) when is_binary(CellId) ->
    case lookup(CellId) of
        undefined ->
            {error, cell_not_found};
        Pid ->
            gen_server:call(Pid, {commit_handover, SubId, HandoverId})
    end.


init(CellId) ->
    Version =
        case aether_upgrade:transitioning() of
            true -> waiting;
            false -> ?AETHER_CELL_VERSION
        end,
    self() ! recover_pending,
    {ok, #state{cell_id = CellId, version = Version}}.

handle_call(get_state, _From, State) ->
    StateMap = #{
        cell_id => State#state.cell_id,
        version => State#state.version,
        queue_length => length(State#state.queue)
    },
    {reply, {ok, StateMap}, State};
handle_call(
    {read_dispatch, DispatchId, Caller},
    _From,
    #state{version = 1} = State
) when ?AETHER_CELL_VERSION >= 2 ->
    case aether_store:get_dispatch(DispatchId) of
        {ok, #aether_dispatch{status = delivered, body = Body}} ->
            {reply, {ok, #{<<"status">> => <<"delivered">>, <<"body">> => Body}}, State};
        {ok, Dispatch} ->
            {reply, dispatch_result(Dispatch, Caller), State};
        Error ->
            {reply, Error, State}
    end;
handle_call({read_dispatch, DispatchId, Caller}, _From, State) ->
    case aether_store:get_dispatch(DispatchId) of
        {ok, Dispatch} -> {reply, dispatch_result(Dispatch, Caller), State};
        Error -> {reply, Error, State}
    end;
handle_call({commit_handover, _, _}, _From, #state{version = waiting} = State) ->
    {reply, {error, not_pending}, State};
handle_call({commit_handover, _, _}, _From, #state{version = 1} = State) when
    ?AETHER_CELL_VERSION >= 2
->
    {reply, {error, not_pending}, State};
handle_call({commit_handover, SubId, HandoverId}, _From, State) ->
    case aether_cell_handover:commit(SubId, HandoverId, State#state.cell_id) of
        {ok, _Sub} -> {reply, ok, State};
        ok -> {reply, ok, State};
        {error, _} = Error -> {reply, Error, State}
    end;
handle_call(_Request, _From, State) ->
    {reply, {error, unknown_request}, State}.

handle_cast(_Msg, #state{version = waiting} = State) ->
    {noreply, State};
handle_cast({commit_handover, SubId, HandoverId}, State) ->
    _ = aether_cell_handover:commit(SubId, HandoverId, State#state.cell_id),
    {noreply, State};
handle_cast({deliver, DispatchId, RecipientRevision}, State) ->
    enqueue_delivery({DispatchId, RecipientRevision, 0}, State);
handle_cast({deliver_retry, DispatchId, RecipientRevision, Retries}, State) ->
    enqueue_delivery({DispatchId, RecipientRevision, Retries}, State);
handle_cast(_Msg, State) ->
    {noreply, State}.

handle_continue({deliver, Entry}, #state{version = 2} = State) ->
    {noreply, process_delivery(Entry, State)}.

handle_info(recover_pending, State) ->
    case aether_upgrade:transitioning() of
        true ->
            erlang:send_after(25, self(), recover_pending),
            {noreply, State};
        false ->
            aether_cell_recovery:start(State#state.cell_id),
            Version =
                case State#state.version of
                    waiting -> ?AETHER_CELL_VERSION;
                    V -> V
                end,
            {noreply, State#state{version = Version}}
    end;
handle_info({retry_local, _}, #state{version = 1} = State) when ?AETHER_CELL_VERSION >= 2 ->
    {noreply, State};
handle_info({retry_local, Entry}, State) ->
    {noreply, process_delivery(Entry, State)};
handle_info({retry_index, SubId, CellId, Revision, RetryCount}, State) ->
    aether_cell_handover:retry_index(SubId, CellId, Revision, RetryCount),
    {noreply, State};
handle_info({retry_forward, Entry, Target}, #state{cell_id = CellId, queue = Queue} = State) ->
    Rest = aether_cell_delivery:retry_forward(Entry, Target, CellId, Queue),
    {noreply, State#state{queue = Rest}};
handle_info(_Info, State) ->
    {noreply, State}.

terminate(_Reason, _State) ->
    ok.

dispatch_result(#aether_dispatch{recipient_id = Caller, status = delivered, body = Body}, Caller) ->
    {ok, #{<<"status">> => <<"delivered">>, <<"body">> => Body}};
dispatch_result(#aether_dispatch{recipient_id = Caller, status = Status}, Caller) ->
    {ok, #{<<"status">> => atom_to_binary(Status)}};
dispatch_result(_, _) ->
    {error, not_found}.

code_change(1, #state{version = waiting} = State, v2) ->
    {ok, State};
code_change(1, #state{version = 1, cell_id = CellId, queue = Queue} = State, v2) when
    is_binary(CellId), is_list(Queue)
->
    case lists:all(fun valid_entry/1, Queue) of
        true ->
            self() ! recover_pending,
            {ok, State#state{version = 2}};
        false ->
            {error, invalid_cell_state}
    end;
code_change(2, #state{version = waiting} = State, v1) ->
    {ok, State};
code_change(2, #state{version = 2, cell_id = CellId, queue = Queue} = State, v1) when
    is_binary(CellId), is_list(Queue)
->
    case lists:all(fun valid_entry/1, Queue) of
        true ->
            {ok, State#state{version = 1}};
        false ->
            {error, invalid_cell_state}
    end;
code_change(_OldVsn, _State, _Extra) ->
    {error, invalid_cell_state}.

valid_entry({Id, Revision, Retries}) ->
    is_binary(Id) andalso is_integer(Revision) andalso is_integer(Retries) andalso
        Retries >= 0;
valid_entry(_) ->
    false.


enqueue_delivery(Entry, #state{version = Version, queue = Queue} = State) ->
    NewState = State#state{queue = Queue ++ [Entry]},
    case Version of
        1 -> {noreply, process_delivery(Entry, NewState)};
        2 -> {noreply, NewState, {continue, {deliver, Entry}}}
    end.

process_delivery(Entry, #state{cell_id = CellId, queue = Queue} = State) ->
    State#state{queue = aether_cell_delivery:process(Entry, CellId, Queue)}.
