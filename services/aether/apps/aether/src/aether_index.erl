-module(aether_index).
-behaviour(gen_server).

-export([start_link/0, start_link/1, heir/1]).
-export([lookup/1, register/3, update/3, recover_from_store/0, recovery_open/0, recovery_owner/0]).
-export([init/1, handle_call/3, handle_cast/2, handle_info/2, terminate/2]).

-include("aether_records.hrl").

-define(INDEX_TAB, aether_subscriber_index).
-define(OWNER, aether_index_owner).
-define(MAX_RETRY_DELAY, 1000).

-record(state, {
    table :: ets:tid() | undefined,
    generation = 0 :: integer(),
    heir :: pid() | atom(),
    gift :: term(),
    retry :: {reference(), reference()} | undefined,
    retry_delay = 50 :: pos_integer()
}).

-spec start_link() -> {ok, pid()} | ignore | {error, term()}.
start_link() ->
    start_link([]).

-spec start_link(list()) -> {ok, pid()} | ignore | {error, term()}.
start_link(Opts) ->
    gen_server:start_link({local, ?OWNER}, ?MODULE, Opts, []).

heir(Parent) ->
    {heir, Parent, index}.

recovery_open() -> persistent_term:get(aether_index_recovery_open, false).
recovery_owner() -> persistent_term:get(aether_index_recovery_owner, undefined).

-spec lookup(binary()) -> {ok, binary()} | stale.
lookup(SubId) when is_binary(SubId) ->
    try
        Table = ets:whereis(?INDEX_TAB),
        case {whereis(?OWNER), ets:lookup(Table, ready), ets:lookup(Table, SubId)} of
            {Owner, [{ready, Owner, Generation}], [{SubId, CellId, _, Generation}]} ->
                case
                    ets:info(Table, owner) =:= Owner andalso
                        ets:lookup(Table, ready) =:= [{ready, Owner, Generation}]
                of
                    true -> {ok, CellId};
                    false -> stale
                end;
            _ ->
                stale
        end
    catch
        error:badarg -> stale
    end.

-spec register(binary(), binary(), integer()) -> ok.
register(SubId, CellId, Revision) when is_binary(SubId), is_binary(CellId) ->
    gen_server:call(?OWNER, {write, SubId, CellId, Revision}).

-spec update(binary(), binary(), integer()) -> ok.
update(SubId, CellId, Revision) when is_binary(SubId), is_binary(CellId) ->
    gen_server:call(?OWNER, {write, SubId, CellId, Revision}).

-spec recover_from_store() -> ok | {error, term()}.
recover_from_store() ->
    try
        gen_server:call(?OWNER, recover_from_store)
    catch
        exit:Reason -> {error, Reason}
    end.

init(Opts) ->
    {Heir, Gift} =
        case lists:keyfind(heir, 1, Opts) of
            {heir, Parent, Data} -> {Parent, Data};
            _ -> {none, undefined}
        end,
    persistent_term:put(aether_index_recovery_owner, self()),
    persistent_term:put(aether_index_recovery_open, true),
    {_, State} = recover(#state{heir = Heir, gift = Gift}),
    timer:sleep(250),
    persistent_term:put(aether_index_recovery_open, false),
    persistent_term:put(aether_index_recovery_owner, undefined),
    {ok, State}.

handle_call({write, SubId, CellId, Revision}, _From, State) ->
    {reply, ok, write(SubId, CellId, Revision, State)};
handle_call(recover_from_store, _From, State) ->
    {Reply, NewState} = recover(State),
    {reply, Reply, NewState};
handle_call(_Request, _From, State) ->
    {reply, {error, unknown_request}, State}.

handle_cast(
    {index_heir_started, Name, Pid},
    #state{heir = Name, table = Table, gift = Gift} = State
) when
    is_atom(Name), is_pid(Pid)
->
    case whereis(Name) =:= Pid andalso owns_table(Table) of
        true -> ets:setopts(Table, {heir, Pid, Gift});
        false -> ok
    end,
    {noreply, State};
handle_cast(_Msg, State) ->
    {noreply, State}.

handle_info({retry_recovery, Token}, #state{retry = {Token, _}} = State) ->
    {_, NewState} = recover(State#state{retry = undefined}),
    {noreply, NewState};
handle_info(_Info, State) ->
    {noreply, State}.

terminate(_Reason, _State) ->
    ok.

resolve_heir(Pid) when is_pid(Pid) -> Pid;
resolve_heir(none) -> undefined;
resolve_heir(Name) -> whereis(Name).

owns_table(Table) ->
    Table =/= undefined andalso ets:whereis(?INDEX_TAB) =:= Table andalso
        ets:info(Table, owner) =:= self().

acquire(#state{table = Table} = State) when Table =/= undefined ->
    State;
acquire(#state{heir = Heir, gift = Gift} = State) ->
    HeirOpt =
        case resolve_heir(Heir) of
            undefined -> {heir, none};
            Pid -> {heir, Pid, Gift}
        end,
    Table =
        case ets:whereis(?INDEX_TAB) of
            undefined ->
                ets:new(?INDEX_TAB, [
                    named_table,
                    set,
                    protected,
                    {read_concurrency, true},
                    HeirOpt
                ]),
                ets:whereis(?INDEX_TAB);
            Existing ->
                case ets:info(Existing, owner) of
                    Owner when Owner =:= self() -> ok;
                    Holder when is_pid(Holder) ->
                        ok = aether_index_heir:reclaim(Holder, Existing)
                end,
                true = owns_table(Existing),
                case HeirOpt of
                    {heir, none} -> ok;
                    _ -> true = ets:setopts(Existing, HeirOpt)
                end,
                true = ets:delete(Existing, ready),
                Existing
        end,
    State#state{table = Table}.

recover(State) ->
    try acquire(State) of
        Acquired ->
            case rebuild(Acquired) of
                {ok, Ready} -> {ok, cancel_retry(Ready)};
                {error, Reason} = Error -> {Error, schedule_retry(Reason, Acquired)}
            end
    catch
        _:Failure -> {{error, Failure}, schedule_retry(Failure, State)}
    end.

schedule_retry(Reason, #state{retry = undefined, retry_delay = Delay} = State) ->
    case Delay of
        ?MAX_RETRY_DELAY ->
            logger:warning("aether_index: recovery failed (~p); retrying in ~p ms", [Reason, Delay]);
        _ ->
            ok
    end,
    Token = make_ref(),
    Timer = erlang:send_after(Delay, self(), {retry_recovery, Token}),
    State#state{retry = {Token, Timer}, retry_delay = min(Delay * 2, ?MAX_RETRY_DELAY)};
schedule_retry(_Reason, State) ->
    State.

cancel_retry(#state{retry = Retry} = State) ->
    case Retry of
        {_, Timer} -> erlang:cancel_timer(Timer);
        undefined -> ok
    end,
    State#state{retry = undefined, retry_delay = 50}.

write(_SubId, _CellId, _Revision, #state{generation = 0} = State) ->
    State;
write(SubId, CellId, Revision, #state{table = Table, generation = Gen} = State) ->
    case ets:lookup(Table, SubId) of
        [{SubId, _, Current, Gen}] when Revision =< Current -> State;
        [{SubId, _, _, Gen}] ->
            true = ets:insert(Table, {SubId, CellId, Revision, Gen}),
            State;
        _ ->
            try aether_store:get_subscriber(SubId) of
                {ok, #aether_subscriber{cell_id = CellId, revision = Revision}} ->
                    true = ets:insert(Table, {SubId, CellId, Revision, Gen}),
                    State;
                _ ->
                    State
            catch
                error:Reason -> schedule_retry(Reason, State)
            end
    end.

rebuild(#state{table = Table} = State) ->
    try aether_store:all_subscribers() of
        Subscribers ->
            Generation = erlang:unique_integer([monotonic, positive]),
            Rows = [
                {Id, Cell, Revision, Generation}
             || #aether_subscriber{
                    subscriber_id = Id,
                    cell_id = Cell,
                    revision = Revision
                } <- Subscribers
            ],
            true = ets:delete_all_objects(Table),
            true = ets:insert(Table, [{ready, self(), Generation} | Rows]),
            {ok, State#state{generation = Generation}}
    catch
        error:Reason -> {error, Reason}
    end.
