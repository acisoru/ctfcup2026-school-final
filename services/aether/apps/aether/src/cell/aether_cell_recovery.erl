-module(aether_cell_recovery).

-export([start/1]).

-include("aether_records.hrl").

-spec start(binary()) -> ok.
start(CellId) ->
    Cell = self(),
    _ = spawn(fun() -> scan(Cell, CellId) end),
    ok.

scan(Cell, CellId) ->
    case aether_store:pending_work(CellId) of
        {atomic, {Handovers, Deliveries}} ->
            lists:foreach(
                fun(#aether_handover{handover_id = Id, subscriber_id = SubId}) ->
                    gen_server:cast(Cell, {commit_handover, SubId, Id})
                end,
                Handovers
            ),
            lists:foreach(
                fun({Id, Target, Revision}) -> aether_cell:deliver(Target, Id, Revision) end,
                Deliveries
            );
        {aborted, _} ->
            erlang:send_after(100, Cell, recover_pending)
    end.
