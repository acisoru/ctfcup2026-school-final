-module(aether_diag_scratch).
-include_lib("kernel/include/file.hrl").


-export([tmp_base/0, make_tmp_dir/0, remove_dir/1, sweep_stale/1]).

-define(STALE_AGE_S, 300).
-define(STALE_MAX, 1000).

tmp_base() ->
    case os:getenv("AETHER_DIAG_TMP") of
        false ->
            case os:getenv("TMPDIR") of
                false -> "/tmp";
                T -> T
            end;
        B ->
            B
    end.

make_tmp_dir() ->
    Base = tmp_base(),
    Name = "aether_diag_" ++ binary_to_list(binary:encode_hex(crypto:strong_rand_bytes(8))),
    Dir = filename:absname(filename:join(Base, Name)),
    ok = filelib:ensure_path(Base),
    ok = file:make_dir(Dir),
    ok = file:change_mode(Dir, 8#700),
    Dir.

remove_dir(Dir) ->
    case file:list_dir(Dir) of
        {ok, Files} ->
            [file:delete(filename:join(Dir, F)) || F <- Files],
            file:del_dir(Dir);
        _ ->
            ok
    end.

sweep_stale(Base) ->
    case file:list_dir(Base) of
        {ok, Names} ->
            Now = erlang:universaltime(),
            Stale = [
                N
             || N <- lists:sublist(Names, ?STALE_MAX),
                is_diag_dir_name(N),
                stale(filename:join(Base, N), Now)
            ],
            [remove_dir(filename:join(Base, N)) || N <- Stale],
            ok;
        _ ->
            ok
    end.

is_diag_dir_name("aether_diag_" ++ Hex) ->
    length(Hex) =:= 16 andalso
        lists:all(
            fun(C) ->
                (C >= $0 andalso C =< $9) orelse
                    (C >= $A andalso C =< $F)
            end,
            Hex
        );
is_diag_dir_name(_) ->
    false.

stale(Path, Now) ->
    case file:read_file_info(Path, [{time, universal}]) of
        {ok, #file_info{type = directory, mtime = M}} ->
            calendar:datetime_to_gregorian_seconds(Now) -
                calendar:datetime_to_gregorian_seconds(M) > ?STALE_AGE_S;
        _ ->
            false
    end.
