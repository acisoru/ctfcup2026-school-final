-module(aether_session).
-export([create_account/3, new/2, auth/1]).

-define(SESSION_TTL, 900).

-include("aether_records.hrl").

-spec create_account(binary(), binary(), binary()) -> {ok, binary()} | {error, term()}.
create_account(Login, Password, CellId) ->
    SubId = generate_subscriber_id(),
    Salt = crypto:strong_rand_bytes(16),
    User = #aether_user{
        login = Login,
        salt = Salt,
        password_hash = hash_password(Salt, Password),
        subscriber_id = SubId,
        cell_id = CellId,
        created_at = erlang:system_time(second)
    },
    Sub = #aether_subscriber{
        subscriber_id = SubId,
        cell_id = CellId,
        revision = 1,
        login = Login
    },
    case aether_store:create_account_atomic(User, Sub) of
        {ok, _} ->
            try
                aether_index:register(SubId, CellId, 1)
            catch
                _:_ -> ok
            end,
            {ok, SubId};
        {error, account_exists} ->
            {error, account_exists}
    end.

-spec new(binary(), binary()) -> {ok, binary()} | {error, bad_credentials}.
new(Login, Password) ->
    case aether_store:get_user(Login) of
        {ok, #aether_user{salt = Salt, password_hash = StoredHash} = User} ->
            case verify_password(Salt, Password, StoredHash) of
                true ->
                    Token = generate_token(),
                    Session = #aether_session{
                        token = Token,
                        login = Login,
                        subscriber_id = User#aether_user.subscriber_id,
                        cell_id = User#aether_user.cell_id,
                        expires_at = erlang:system_time(second) + ?SESSION_TTL
                    },
                    ok = aether_store:put_session(Session),
                    {ok, Token};
                false ->
                    {error, bad_credentials}
            end;
        {error, not_found} ->
            {error, bad_credentials}
    end.

-spec auth(binary()) -> {ok, map()} | {error, invalid_token | expired}.
auth(Token) ->
    case aether_store:get_session(Token) of
        {ok, #aether_session{login = Login, subscriber_id = SubId, cell_id = CellId}} ->
            {ok, #{
                login => Login,
                subscriber_id => SubId,
                cell_id => CellId
            }};
        {error, expired} ->
            {error, expired};
        {error, not_found} ->
            {error, invalid_token}
    end.


generate_subscriber_id() ->
    Bytes = crypto:strong_rand_bytes(16),
    <<"sub_", (base64:encode(Bytes, #{padding => false}))/binary>>.

generate_token() ->
    Bytes = crypto:strong_rand_bytes(32),
    base64:encode(Bytes, #{padding => false}).

hash_password(Salt, Password) ->
    crypto:hash(sha256, <<Salt/binary, Password/binary>>).

verify_password(Salt, Password, StoredHash) ->
    hash_password(Salt, Password) =:= StoredHash.
