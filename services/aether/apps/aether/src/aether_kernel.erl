-module(aether_kernel).


-export([fault_injection_state/0]).

-define(DIAG_CONTEXT_KEY, aether_diag_context).

-spec fault_injection_state() -> {ok, map()} | {error, not_diag_context}.
fault_injection_state() ->
    case get(?DIAG_CONTEXT_KEY) of
        true ->
            {ok, #{
                fault_injection_enabled => false,
                chaos_mode => disabled,
                internal_version => <<"1.0.0-internal">>,
                build_timestamp => erlang:system_time(second)
            }};
        _ ->
            {error, not_diag_context}
    end.
