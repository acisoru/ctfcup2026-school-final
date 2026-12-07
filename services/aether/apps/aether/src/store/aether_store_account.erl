-module(aether_store_account).


-export([create_user/1, create_account/2, get_session/1]).

-include("aether_records.hrl").

-spec create_user(#aether_user{}) -> {ok, #aether_user{}} | {error, account_exists}.
create_user(User) when is_record(User, aether_user) ->
    aether_store:transaction(fun() -> insert_new(User, []) end).

-spec create_account(#aether_user{}, #aether_subscriber{}) ->
    {ok, #aether_user{}} | {error, account_exists}.
create_account(
    #aether_user{login = Login, subscriber_id = SubId} = User,
    #aether_subscriber{login = Login, subscriber_id = SubId} = Sub
) ->
    aether_store:sync_transaction(fun() -> insert_new(User, [Sub]) end).

insert_new(#aether_user{login = Login} = User, Extra) ->
    case mnesia:read(aether_user, Login) of
        [] ->
            mnesia:write(User),
            lists:foreach(fun mnesia:write/1, Extra),
            {ok, User};
        [_Existing] ->
            {error, account_exists}
    end.

-spec get_session(binary()) -> {ok, #aether_session{}} | {error, not_found | expired}.
get_session(Token) when is_binary(Token) ->
    Now = erlang:system_time(second),
    case mnesia:transaction(fun() -> mnesia:read(aether_session, Token) end) of
        {atomic, [#aether_session{expires_at = ExpiresAt} = Session]} when ExpiresAt > Now ->
            {ok, Session};
        {atomic, [_Expired]} ->
            spawn(fun() -> delete_session(Token) end),
            {error, expired};
        {atomic, []} ->
            {error, not_found}
    end.

delete_session(Token) ->
    try
        mnesia:transaction(fun() -> mnesia:delete({aether_session, Token}) end)
    catch
        Class:Reason ->
            logger:warning(
                "aether_store: lazy session delete failed for token ~p: ~p:~p~n",
                [Token, Class, Reason]
            )
    end.
