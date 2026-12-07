-module(aether_cell_registry).

-export([register_name/2, unregister_name/1, whereis_name/1, send/2]).
-export([init/0]).

-define(REGISTRY_TAB, aether_cell_registry).


register_name(CellId, Pid) ->
    case whereis_name(CellId) of
        undefined ->
            case ets:insert_new(?REGISTRY_TAB, {CellId, Pid}) of
                true -> yes;
                false -> no
            end;
        _ ->
            no
    end.

unregister_name(CellId) ->
    ets:delete_object(?REGISTRY_TAB, {CellId, self()}),
    ok.

whereis_name(CellId) ->
    case entries(CellId) of
        [{CellId, Pid}] ->
            case is_process_alive(Pid) of
                true ->
                    Pid;
                false ->
                    try
                        ets:delete_object(?REGISTRY_TAB, {CellId, Pid})
                    catch
                        error:badarg -> ok
                    end,
                    whereis_name(CellId)
            end;
        [] ->
            undefined
    end.

send(CellId, Msg) ->
    case whereis_name(CellId) of
        undefined ->
            exit({badarg, {CellId, Msg}});
        Pid ->
            Pid ! Msg,
            Pid
    end.


init() ->
    ets:new(?REGISTRY_TAB, [named_table, set, public, {write_concurrency, true}]).

entries(CellId) ->
    try
        ets:lookup(?REGISTRY_TAB, CellId)
    catch
        error:badarg -> []
    end.
