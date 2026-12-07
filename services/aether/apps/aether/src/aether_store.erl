-module(aether_store).


-export([init/0, stop/0]).
-export([put_user/1, get_user/1, create_user_atomic/1, create_account_atomic/2]).
-export([put_session/1, get_session/1]).
-export([put_dispatch/1, get_dispatch/1, update_dispatch_delivered/3, update_dispatch_failed/1]).
-export([create_dispatch_atomic/2, create_dispatch_atomic/3, random_dispatch_id/0]).
-export([put_handover/1, get_handover/1, get_handover_by_key/2, update_handover_failed/1]).
-export([create_handover_atomic/1, commit_handover_atomic/3, pending_work/1]).
-export([put_subscriber/1, get_subscriber/1, update_subscriber_cell/2, all_subscribers/0]).
-export([upgrade_phase/1, set_upgrade_phase/2, commit_upgrade/2]).
-export([cleanup_old_records/0]).
-export([transaction/1, sync_transaction/1]).

-include("aether_records.hrl").

-define(TABLES, [
    aether_user,
    aether_session,
    aether_dispatch,
    aether_handover,
    aether_subscriber,
    aether_upgrade_status
]).


-spec init() -> ok | {error, term()}.
init() ->
    Dir = mnesia_dir(),
    filelib:ensure_dir(filename:join(Dir, "dummy")),
    application:set_env(mnesia, dir, Dir),
    Node = node(),
    case mnesia:create_schema([Node]) of
        ok -> ok;
        {error, {Node, {already_exists, Node}}} -> ok;
        {error, Reason} -> error({schema_create_failed, Reason})
    end,
    case mnesia:start() of
        ok -> ok;
        {error, {already_started, mnesia}} -> ok;
        {error, MnesiaReason} -> error({mnesia_start_failed, MnesiaReason})
    end,
    lists:foreach(fun create_table/1, ?TABLES),
    ok = mnesia:wait_for_tables(?TABLES, 30000).

-spec stop() -> ok.
stop() ->
    mnesia:stop(),
    ok.

mnesia_dir() ->
    case os:getenv("AETHER_MNESIA_DIR") of
        false -> "data/mnesia";
        Dir -> Dir
    end.

create_table(Table) ->
    Opts = [
        {attributes, fields(Table)},
        {disc_copies, [node()]},
        {type, set}
        | indexes(Table)
    ],
    case mnesia:create_table(Table, Opts) of
        {atomic, ok} -> ok;
        {aborted, {already_exists, Table}} -> ok;
        {aborted, Reason} -> error({table_create_failed, Table, Reason})
    end.

fields(aether_user) -> record_info(fields, aether_user);
fields(aether_session) -> record_info(fields, aether_session);
fields(aether_dispatch) -> record_info(fields, aether_dispatch);
fields(aether_handover) -> record_info(fields, aether_handover);
fields(aether_subscriber) -> record_info(fields, aether_subscriber);
fields(aether_upgrade_status) -> record_info(fields, aether_upgrade_status).

indexes(aether_handover) -> [{index, [subscriber_id, idempotency_key]}];
indexes(_) -> [].


-spec transaction(fun(() -> T)) -> T.
transaction(Fun) ->
    result(mnesia:transaction(Fun)).

-spec sync_transaction(fun(() -> T)) -> T.
sync_transaction(Fun) ->
    result(mnesia:sync_transaction(Fun)).

result({atomic, Result}) -> Result;
result({aborted, Reason}) -> error({transaction_failed, Reason}).

write(Record) ->
    {atomic, ok} = mnesia:transaction(fun() -> mnesia:write(Record) end),
    ok.

read(Table, Key) ->
    case mnesia:transaction(fun() -> mnesia:read(Table, Key) end) of
        {atomic, [Record]} -> {ok, Record};
        {atomic, []} -> {error, not_found}
    end.


-spec put_user(#aether_user{}) -> ok.
put_user(User) when is_record(User, aether_user) -> write(User).

-spec get_user(binary()) -> {ok, #aether_user{}} | {error, not_found}.
get_user(Login) when is_binary(Login) -> read(aether_user, Login).

create_user_atomic(User) -> aether_store_account:create_user(User).

create_account_atomic(User, Sub) -> aether_store_account:create_account(User, Sub).

-spec put_session(#aether_session{}) -> ok.
put_session(Session) when is_record(Session, aether_session) -> write(Session).

get_session(Token) -> aether_store_account:get_session(Token).


-spec put_dispatch(#aether_dispatch{}) -> ok.
put_dispatch(Dispatch) when is_record(Dispatch, aether_dispatch) -> write(Dispatch).

-spec get_dispatch(binary()) -> {ok, #aether_dispatch{}} | {error, not_found}.
get_dispatch(DispatchId) when is_binary(DispatchId) -> read(aether_dispatch, DispatchId).

create_dispatch_atomic(Dispatch, RecipientId) ->
    aether_store_dispatch:create(Dispatch, RecipientId, fun random_dispatch_id/0).

create_dispatch_atomic(Dispatch, RecipientId, IdFun) ->
    aether_store_dispatch:create(Dispatch, RecipientId, IdFun).

random_dispatch_id() -> aether_store_dispatch:random_id().

update_dispatch_delivered(DispatchId, CellId, ExpectedRevision) ->
    aether_store_dispatch:mark_delivered(DispatchId, CellId, ExpectedRevision).

update_dispatch_failed(DispatchId) -> aether_store_dispatch:mark_failed(DispatchId).


-spec put_handover(#aether_handover{}) -> ok.
put_handover(Handover) when is_record(Handover, aether_handover) -> write(Handover).

-spec get_handover(binary()) -> {ok, #aether_handover{}} | {error, not_found}.
get_handover(HandoverId) when is_binary(HandoverId) -> read(aether_handover, HandoverId).

get_handover_by_key(SubId, Key) -> aether_store_handover:get_by_key(SubId, Key).

update_handover_failed(HandoverId) -> aether_store_handover:mark_failed(HandoverId).

create_handover_atomic(Handover) -> aether_store_handover:create(Handover).

commit_handover_atomic(HandoverId, SubId, TargetCellId) ->
    aether_store_handover:commit(HandoverId, SubId, TargetCellId).

pending_work(CellId) -> aether_store_handover:pending_work(CellId).


-spec put_subscriber(#aether_subscriber{}) -> ok.
put_subscriber(Sub) when is_record(Sub, aether_subscriber) -> write(Sub).

-spec get_subscriber(binary()) -> {ok, #aether_subscriber{}} | {error, not_found}.
get_subscriber(SubId) when is_binary(SubId) -> read(aether_subscriber, SubId).

-spec update_subscriber_cell(binary(), binary()) -> {ok, #aether_subscriber{}} | {error, not_found}.
update_subscriber_cell(SubId, NewCellId) when is_binary(SubId), is_binary(NewCellId) ->
    transaction(fun() ->
        case mnesia:read(aether_subscriber, SubId, write) of
            [#aether_subscriber{revision = Revision} = Sub] ->
                Updated = Sub#aether_subscriber{cell_id = NewCellId, revision = Revision + 1},
                mnesia:write(Updated),
                {ok, Updated};
            [] ->
                {error, not_found}
        end
    end).

-spec all_subscribers() -> [#aether_subscriber{}].
all_subscribers() ->
    transaction(fun() -> mnesia:match_object(#aether_subscriber{_ = '_'}) end).


upgrade_phase(Release) ->
    {atomic, Rows} = mnesia:transaction(fun() -> mnesia:read(aether_upgrade_status, Release) end),
    case Rows of
        [#aether_upgrade_status{phase = Phase}] -> Phase;
        [] -> undefined
    end.

set_upgrade_phase(Release, Phase) ->
    {atomic, ok} = mnesia:sync_transaction(fun() ->
        mnesia:write(#aether_upgrade_status{release = Release, phase = Phase})
    end),
    mnesia:sync_log().

commit_upgrade(Target, From) ->
    {atomic, ok} = mnesia:sync_transaction(fun() ->
        mnesia:write(#aether_upgrade_status{release = Target, phase = permanent}),
        mnesia:delete({aether_upgrade_status, From})
    end),
    mnesia:sync_log().

-spec cleanup_old_records() -> ok.
cleanup_old_records() -> aether_store_cleanup:run().
