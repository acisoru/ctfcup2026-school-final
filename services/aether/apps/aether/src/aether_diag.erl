-module(aether_diag).


-export([submit_beam/2, normalize_sample/1]).

-define(MAX_BEAM_BYTES, 262144).
-define(MAX_SAMPLE_SIZE, 1024).
-define(MAX_MEASUREMENT, 1000000000).
-define(VALIDATOR_TIMEOUT_MS, 5000).
-define(VALIDATOR_BIN, "aether_validator_cli").

-export([validate_with_rust_beam/1, find_validator/0]).


-spec submit_beam(binary(), term()) -> {ok, atom() | {dispatch, binary()}} | {error, atom()}.
submit_beam(BeamBinary, Sample) when
    is_binary(BeamBinary),
    byte_size(BeamBinary) =< ?MAX_BEAM_BYTES
->
    case normalize_sample(Sample) of
        {error, _} = Err ->
            Err;
        {ok, List} ->
            Check = fun() -> validate_with_rust_beam(BeamBinary) end,
            aether_diag_runtime:execute_beam(BeamBinary, List, Check)
    end;
submit_beam(BeamBinary, _) when is_binary(BeamBinary) ->
    {error, rejected};
submit_beam(_, _) ->
    {error, bad_request}.

-spec normalize_sample(term()) -> {ok, [non_neg_integer()]} | {error, invalid_sample}.
normalize_sample(N) when is_integer(N, 0, ?MAX_MEASUREMENT) ->
    {ok, [N]};
normalize_sample(M) when is_map(M), map_size(M) > 0, map_size(M) =< ?MAX_SAMPLE_SIZE ->
    Pairs = maps:to_list(M),
    case lists:all(fun({K, V}) -> is_binary(K) andalso valid_number(V) end, Pairs) of
        true -> {ok, lists:sort([round(V) || {_, V} <- Pairs, is_number(V)])};
        false -> {error, invalid_sample}
    end;
normalize_sample(_) ->
    {error, invalid_sample}.

-spec valid_number(term()) -> boolean().
valid_number(V) when is_integer(V) -> V >= 0 andalso V =< ?MAX_MEASUREMENT;
valid_number(V) when is_float(V) -> V >= 0.0 andalso V =< ?MAX_MEASUREMENT;
valid_number(_) -> false.


validate_with_rust_beam(BeamBinary) when is_binary(BeamBinary) ->
    case call_validator_beam(BeamBinary) of
        <<"accept">> ->
            accept;
        <<"reject:", Reason/binary>> ->
            {reject, Reason};
        <<"error:", Error/binary>> ->
            {error, Error};
        Other ->
            logger:warning("Unexpected validator response: ~p~n", [Other]),
            {error, unexpected_response}
    end.

call_validator_beam(BeamBinary) ->
    case find_validator() of
        {ok, Path} ->
            Dir = aether_diag_scratch:make_tmp_dir(),
            try
                File = filename:join(Dir, "candidate.beam"),
                ok = file:write_file(File, BeamBinary),
                run_validator(Path, File)
            after
                aether_diag_scratch:remove_dir(Dir)
            end;
        {error, not_found} ->
            missing_validator_verdict()
    end.

-ifdef(TEST).
missing_validator_verdict() ->
    case os:getenv("AETHER_VALIDATOR_ALLOW_MISSING") of
        "1" ->
            logger:warning("[aether_diag] TEST-ONLY: validator missing, accepting~n"),
            <<"accept">>;
        _ ->
            logger:error("[aether_diag] validator binary not found, rejecting~n"),
            <<"error:validator_unavailable">>
    end.
-else.
missing_validator_verdict() ->
    logger:error("[aether_diag] validator binary not found, rejecting~n"),
    <<"error:validator_unavailable">>.
-endif.

run_validator(Path, File) ->
    Opts = [{args, [File]}, {line, 4096}, binary, exit_status, stderr_to_stdout, hide, use_stdio],
    try aether_diag_port:open(Path, Opts) of
        {Port, OsPid} ->
            Deadline = erlang:monotonic_time(millisecond) + ?VALIDATOR_TIMEOUT_MS,
            case validator_output(Port, Deadline, <<>>) of
                timeout ->
                    aether_diag_port:release(Port, OsPid, false),
                    <<"error:validator_timeout">>;
                {ok, Line} ->
                    aether_diag_port:release(Port, OsPid, true),
                    string:trim(Line)
            end
    catch
        _:_ -> <<"error:validator_unavailable">>
    end.

validator_output(Port, Deadline, Acc) ->
    Left = max(0, Deadline - erlang:monotonic_time(millisecond)),
    receive
        {Port, {data, {eol, Line}}} when Acc =:= <<>> ->
            validator_output(Port, Deadline, Line);
        {Port, {data, _}} ->
            validator_output(Port, Deadline, Acc);
        {Port, {exit_status, _}} ->
            {ok, Acc}
    after Left ->
        timeout
    end.

find_validator() ->
    Path =
        case os:getenv("AETHER_VALIDATOR_PATH") of
            false ->
                case code:priv_dir(aether) of
                    {error, _} -> undefined;
                    Priv -> filename:join(Priv, ?VALIDATOR_BIN)
                end;
            Override ->
                Override
        end,
    case is_list(Path) andalso filelib:is_file(Path) of
        true -> {ok, Path};
        false -> {error, not_found}
    end.
