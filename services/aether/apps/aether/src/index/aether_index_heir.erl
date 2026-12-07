-module(aether_index_heir).
-behaviour(gen_server).

-export([start_link/0, start_link/1, reclaim/1, reclaim/2]).

-ifdef(TEST).
-include_lib("eunit/include/eunit.hrl").
-endif.
-export([init/1, handle_call/3, handle_cast/2, handle_info/2]).

-define(INDEX_TAB, aether_subscriber_index).

start_link() ->
    start_link(?MODULE).

start_link(Name) ->
    gen_server:start_link({local, Name}, ?MODULE, [Name], []).

reclaim(Heir) ->
    reclaim(Heir, ets:whereis(?INDEX_TAB)).

reclaim(Heir, Table) ->
    gen_server:call(Heir, {reclaim, Table}).

init([Name]) ->
    gen_server:cast(aether_index_owner, {index_heir_started, Name, self()}),
    case Name of
        ?MODULE -> gen_server:cast(aether_index_custodian, rearm_standby);
        _ -> ok
    end,
    {ok, Name}.

handle_call({reclaim, Table}, {Owner, _Tag}, State) ->
    case whereis(aether_index_owner) =:= Owner andalso holds(Table) of
        true ->
            case transfer(Table, Owner) of
                ok ->
                    {reply, ok, State};
                {error, _} = Error ->
                    maybe_arm_standby(Table, State),
                    {reply, Error, State}
            end;
        false ->
            {reply, {error, index_not_held}, State}
    end.

handle_cast(rearm_standby, State) ->
    maybe_arm_standby(ets:whereis(?INDEX_TAB), State),
    {noreply, State};
handle_cast(_Message, State) ->
    {noreply, State}.

handle_info({'ETS-TRANSFER', Table, _From, index}, State) ->
    maybe_arm_standby(Table, State),
    {noreply, State};
handle_info(_Message, State) ->
    {noreply, State}.

holds(Table) ->
    Table =/= undefined andalso ets:whereis(?INDEX_TAB) =:= Table andalso
        ets:info(Table, owner) =:= self().

maybe_arm_standby(Table, aether_index_custodian) ->
    case holds(Table) of
        true ->
            case whereis(?MODULE) of
                undefined -> ok;
                Standby -> ets:setopts(Table, {heir, Standby, index})
            end;
        false ->
            ok
    end;
maybe_arm_standby(_, _) ->
    ok.

transfer(Table, Owner) ->
    Backup =
        case whereis(aether_index_custodian) of
            undefined -> self();
            Custodian -> Custodian
        end,
    try
        true = ets:setopts(Table, {heir, Backup, index}),
        true = ets:give_away(Table, Owner, reclaimed),
        ok
    catch
        error:badarg -> {error, transfer_failed}
    end.

-ifdef(TEST).
failed_handoff_keeps_table_test() ->
    Table = ets:new(handoff_test, [protected]),
    {Dead, Ref} = spawn_monitor(fun() -> ok end),
    receive
        {'DOWN', Ref, process, Dead, normal} -> ok
    end,
    ?assertEqual({error, transfer_failed}, transfer(Table, Dead)),
    ?assertEqual(self(), ets:info(Table, owner)),
    Parent = self(),
    Next = spawn(fun() ->
        receive
            {'ETS-TRANSFER', Table, Parent, reclaimed} -> ok
        end
    end),
    ?assertEqual(ok, transfer(Table, Next)),
    receive
        {'ETS-TRANSFER', Table, Next, index} -> ok
    after 1000 -> error(table_lost)
    end,
    ?assertEqual(self(), ets:info(Table, owner)),
    ets:delete(Table).
-endif.
