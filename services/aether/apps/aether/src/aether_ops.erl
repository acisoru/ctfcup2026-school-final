-module(aether_ops).
-export([handle/3]).


-include("aether_records.hrl").


-spec handle(binary(), map(), map() | undefined) -> {ok, map()} | {error, atom()}.
handle(Op, Args, Session) ->
    try
        handle_op(Op, Args, Session)
    catch
        error:badarg -> {error, bad_request};
        error:{badmatch, _} -> {error, bad_request};
        error:badkey -> {error, bad_request}
    end.


handle_op(<<"account.create">>, Args, _Session) ->
    Login = maps:get(<<"login">>, Args, undefined),
    Password = maps:get(<<"password">>, Args, undefined),
    CellId = maps:get(<<"cell_id">>, Args, undefined),
    case {Login, Password, CellId} of
        {undefined, _, _} ->
            {error, bad_request};
        {_, undefined, _} ->
            {error, bad_request};
        {_, _, undefined} ->
            {error, bad_request};
        _ when not is_binary(Login); not is_binary(Password); not is_binary(CellId) ->
            {error, bad_request};
        _ when byte_size(CellId) =:= 0 ->
            {error, bad_request};
        _ ->
            case aether_session:create_account(Login, Password, CellId) of
                {ok, SubId} ->
                    {ok, #{<<"subscriber_id">> => SubId}};
                {error, account_exists} ->
                    {error, account_exists}
            end
    end;
handle_op(<<"session.create">>, Args, _Session) ->
    Login = maps:get(<<"login">>, Args, undefined),
    Password = maps:get(<<"password">>, Args, undefined),
    case {Login, Password} of
        {undefined, _} ->
            {error, bad_request};
        {_, undefined} ->
            {error, bad_request};
        _ when not is_binary(Login); not is_binary(Password) ->
            {error, bad_request};
        _ ->
            case aether_session:new(Login, Password) of
                {ok, Token} ->
                    {ok, #{<<"token">> => Token}};
                {error, bad_credentials} ->
                    {error, bad_credentials}
            end
    end;
handle_op(<<"network.maintenance">>, _Args, _Session) ->
    ok = aether_upgrade:maintenance_window(),
    {ok, #{<<"status">> => <<"accepted">>}};
handle_op(<<"network.index_restart">>, _Args, _Session) ->
    case whereis(aether_index_owner) of
        Pid when is_pid(Pid) ->
            {ok, #{<<"status">> => <<"accepted">>, <<"restart_index">> => true}};
        undefined ->
            {error, unavailable}
    end;
handle_op(<<"network.status">>, _Args, _Session) ->
    Status = aether_upgrade:status(),
    Version =
        case Status of
            complete -> 2;
            _ -> 1
        end,
    {ok, #{
        <<"cells">> => [
            #{<<"id">> => Id, <<"available">> => true, <<"version">> => Version}
         || Id <- aether_cell_sup:default_cells()
        ],
        <<"maintenance">> => maintenance_view(Status)
    }};

handle_op(<<"subscriber.me">>, _Args, undefined) ->
    {error, unauthorized};
handle_op(<<"subscriber.me">>, _Args, Session) ->
    SubId = maps:get(subscriber_id, Session),
    case aether_store:get_subscriber(SubId) of
        {ok, Sub} ->
            {ok, #{<<"subscriber_id">> => SubId, <<"cell_id">> => Sub#aether_subscriber.cell_id}};
        {error, not_found} ->
            CellId = maps:get(cell_id, Session),
            {ok, #{<<"subscriber_id">> => SubId, <<"cell_id">> => CellId}}
    end;
handle_op(<<"handover.start">>, _Args, undefined) ->
    {error, unauthorized};
handle_op(<<"handover.start">>, Args, Session) ->
    aether_ops_handover:start(Args, Session);
handle_op(<<"handover.status">>, _Args, undefined) ->
    {error, unauthorized};
handle_op(<<"handover.status">>, Args, Session) ->
    aether_ops_handover:status(Args, Session);
handle_op(<<"dispatch.send">>, _Args, undefined) ->
    {error, unauthorized};
handle_op(<<"dispatch.send">>, Args, Session) ->
    aether_ops_dispatch:send(Args, Session);
handle_op(<<"dispatch.read">>, _Args, undefined) ->
    {error, unauthorized};
handle_op(<<"dispatch.read">>, Args, Session) ->
    aether_ops_dispatch:read(Args, Session);
handle_op(<<"diagnostic.run">>, _Args, undefined) ->
    {error, unauthorized};
handle_op(<<"diagnostic.run">>, Args, _Session) ->
    case decode_beam(maps:get(<<"beam">>, Args, undefined)) of
        {error, _} = Err ->
            Err;
        {ok, Beam} ->
            case aether_diag:submit_beam(Beam, maps:get(<<"sample">>, Args, undefined)) of
                {ok, {dispatch, Body}} ->
                    {ok, #{<<"category">> => <<"poor">>, <<"body">> => Body}};
                {ok, Category} ->
                    {ok, #{<<"category">> => atom_to_binary(Category)}};
                {error, invalid_sample} ->
                    {error, invalid_sample};
                {error, rejected} ->
                    {error, invalid_module};
                {error, _} ->
                    {error, diagnostic_failed}
            end
    end;
handle_op(_Op, _Args, _Session) ->
    {error, bad_request}.

decode_beam(B64) when is_binary(B64), byte_size(B64) =< 400000 ->
    try
        {ok, base64:decode(B64)}
    catch
        _:_ -> {error, invalid_module}
    end;
decode_beam(_) ->
    {error, invalid_module}.


maintenance_view(null) ->
    null;
maintenance_view(Stage) when is_atom(Stage) ->
    #{<<"stage">> => atom_to_binary(Stage)}.
