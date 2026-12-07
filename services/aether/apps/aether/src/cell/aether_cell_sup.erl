-module(aether_cell_sup).
-behaviour(supervisor).

-export([start_link/0, start_link/1]).
-export([start_cell/1, stop_cell/1, stop_all/0, default_cells/0]).

-export([init/1]).

-define(SERVER, ?MODULE).


start_link() ->
    supervisor:start_link({local, ?SERVER}, ?MODULE, []).

start_link(Cells) ->
    case start_link() of
        {ok, _} = Result ->
            lists:foreach(fun(CellId) -> {ok, _} = start_cell(CellId) end, Cells),
            Result;
        Error ->
            Error
    end.

default_cells() ->
    [<<"cell_1">>, <<"cell_2">>, <<"cell_3">>].

-spec start_cell(binary()) -> {ok, pid()} | {error, term()}.
start_cell(CellId) when is_binary(CellId) ->
    case supervisor:start_child(?SERVER, [CellId]) of
        {ok, Pid} when is_pid(Pid) -> {ok, Pid};
        {ok, Pid, _Info} when is_pid(Pid) -> {ok, Pid};
        {ok, Other} -> {error, {unexpected_child, Other}};
        {ok, Other, _Info} -> {error, {unexpected_child, Other}};
        {error, Reason} -> {error, Reason}
    end.

-spec stop_cell(binary()) -> ok | {error, term()}.
stop_cell(CellId) when is_binary(CellId) ->
    case aether_cell:lookup(CellId) of
        undefined ->
            {error, not_found};
        Pid ->
            case supervisor:terminate_child(?SERVER, Pid) of
                ok -> ok;
                {error, not_found} -> ok;
                Error -> Error
            end
    end.

-spec stop_all() -> ok.
stop_all() ->
    Children = supervisor:which_children(?SERVER),
    lists:foreach(
        fun({_Id, Pid, _Type, _Modules}) ->
            try
                supervisor:terminate_child(?SERVER, Pid)
            catch
                _:_ -> ok
            end
        end,
        Children
    ),
    ok.


init([]) ->
    _ = aether_cell_registry:init(),
    SupFlags = #{
        strategy => simple_one_for_one,
        intensity => 10,
        period => 60
    },

    CellSpec = #{
        id => aether_cell,
        start => {aether_cell, start_link, []},
        restart => transient,
        shutdown => 5000,
        type => worker,
        modules => [aether_cell]
    },

    {ok, {SupFlags, [CellSpec]}}.
