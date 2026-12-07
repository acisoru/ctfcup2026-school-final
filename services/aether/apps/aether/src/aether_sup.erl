-module(aether_sup).
-behaviour(supervisor).

-export([start_link/0]).
-export([init/1]).

-define(SERVER, ?MODULE).

start_link() ->
    supervisor:start_link({local, ?SERVER}, ?MODULE, []).

init([]) ->
    SupFlags = #{
        strategy => one_for_one,
        intensity => 10,
        period => 60
    },

    IndexCustodianSpec = #{
        id => aether_index_custodian,
        start => {aether_index_heir, start_link, [aether_index_custodian]},
        restart => permanent,
        shutdown => 5000,
        type => worker,
        modules => [aether_index_heir]
    },
    IndexHeirSpec = #{
        id => aether_index_heir,
        start => {aether_index_heir, start_link, []},
        restart => permanent,
        shutdown => 5000,
        type => worker
    },
    IndexSpec = #{
        id => aether_index,
        start => {aether_index, start_link, [[aether_index:heir(aether_index_custodian)]]},
        restart => permanent,
        shutdown => 5000,
        type => worker,
        modules => [aether_index]
    },

    CellSupSpec = #{
        id => aether_cell_sup,
        start => {aether_cell_sup, start_link, [aether_cell_sup:default_cells()]},
        restart => permanent,
        shutdown => infinity,
        type => supervisor,
        modules => [aether_cell_sup]
    },

    Port = get_port(),
    CertFile = get_cert_file(),
    KeyFile = get_key_file(),

    GatewaySpec = #{
        id => aether_gateway,
        start => {aether_gateway, start, [Port, CertFile, KeyFile]},
        restart => permanent,
        shutdown => 5000,
        type => worker,
        modules => [aether_gateway]
    },

    DiagSpec = #{
        id => aether_diag_runtime,
        start => {aether_diag_runtime, start_link, []},
        restart => permanent,
        shutdown => 5000,
        type => worker,
        modules => [aether_diag_runtime]
    },

    CleanupSpec = #{
        id => aether_store_cleanup,
        start => {aether_store_cleanup, start_link, []},
        restart => permanent,
        shutdown => 5000,
        type => worker,
        modules => [aether_store_cleanup]
    },

    {ok,
        {SupFlags, [
            IndexHeirSpec,
            IndexCustodianSpec,
            IndexSpec,
            CellSupSpec,
            DiagSpec,
            GatewaySpec,
            CleanupSpec
        ]}}.

get_port() ->
    case os:getenv("AETHER_PORT") of
        false ->
            6769;
        Val ->
            try list_to_integer(Val) of
                N when N > 0, N < 65536 -> N;
                _ -> 6769
            catch
                _:_ -> 6769
            end
    end.

get_cert_file() ->
    case os:getenv("AETHER_CERT_FILE") of
        false -> "data/certs/server.crt";
        Val -> Val
    end.

get_key_file() ->
    case os:getenv("AETHER_KEY_FILE") of
        false -> "data/certs/server.key";
        Val -> Val
    end.
