-module(aether_diag_runner).


-export([main/0, read_dispatch/1]).

-define(BEAM_FILE, "participant.beam").

main() ->
    try
        [DeadlineStr, Csv] = init:get_plain_arguments(),
        Deadline = list_to_integer(DeadlineStr),
        Sample = [list_to_integer(T) || T <- string:tokens(Csv, ",")],
        watchdogs(Deadline),
        finish(run(Sample))
    catch
        _:_ -> finish({error, runtime_error})
    end.

watchdogs(Deadline) ->
    spawn(fun() ->
        receive
        after Deadline -> erlang:halt(3, [{flush, false}])
        end
    end),
    ok.

run(Sample) ->
    {ok, Beam} = file:read_file(?BEAM_FILE),
    case beam_lib:chunks(Beam, []) of
        {ok, {Mod, _}} when is_atom(Mod) ->
            case
                code:which(Mod) =:= non_existing andalso
                    not erlang:module_loaded(Mod)
            of
                true -> load_and_call(Mod, Beam, Sample);
                false -> {error, rejected}
            end;
        _ ->
            {error, rejected}
    end.

load_and_call(Mod, Beam, Sample) ->
    case code:load_binary(Mod, "participant.beam", Beam) of
        {module, Mod} ->
            case erlang:function_exported(Mod, classify, 1) of
                true ->
                    try Mod:classify(Sample) of
                        good ->
                            {ok, good};
                        degraded ->
                            {ok, degraded};
                        poor ->
                            {ok, poor};
                        {dispatch, Body} when is_binary(Body), byte_size(Body) =< 65536 ->
                            {dispatch, Body};
                        _ ->
                            {error, invalid_result}
                    catch
                        _:_ -> {error, runtime_error}
                    end;
                false ->
                    {error, rejected}
            end;
        _ ->
            {error, rejected}
    end.

read_dispatch(DispatchId) when is_binary(DispatchId), byte_size(DispatchId) =< 128 ->
    io:put_chars(["AETHER_REQUEST ", base64:encode_to_string(DispatchId), "\n"]),
    case io:get_line("") of
        "AETHER_BODY " ++ Encoded -> {ok, base64:decode(string:trim(Encoded))};
        _ -> {error, not_found}
    end.

finish({dispatch, Body}) ->
    io:put_chars(["AETHER_DISPATCH ", base64:encode_to_string(Body), "\n"]),
    erlang:halt(0);
finish({ok, Category}) ->
    io:put_chars(["AETHER_RESULT ", atom_to_list(Category), "\n"]),
    erlang:halt(0);
finish({error, Code}) ->
    io:put_chars(["AETHER_ERROR ", atom_to_list(Code), "\n"]),
    erlang:halt(0).
