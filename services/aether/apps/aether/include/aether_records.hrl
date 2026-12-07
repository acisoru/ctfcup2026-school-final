
-ifndef(AETHER_RECORDS_HRL).
-define(AETHER_RECORDS_HRL, true).

-record(aether_user, {
    login,          % binary() - primary key
    salt,           % binary()
    password_hash,  % binary()
    subscriber_id,  % binary()
    cell_id,        % binary()
    created_at      % integer() - unix timestamp
}).

-record(aether_session, {
    token,          % binary() - primary key
    login,          % binary()
    subscriber_id,  % binary()
    cell_id,        % binary()
    expires_at      % integer() - unix timestamp
}).

-record(aether_dispatch, {
    dispatch_id,        % binary() - primary key
    sender_id,          % binary()
    recipient_id,       % binary()
    recipient_revision, % integer() - queued revision, updated to the delivered binding
    body,               % binary()
    status,             % pending | delivered | failed
    created_at,         % integer() - unix timestamp
    delivered_at        % integer() | undefined - unix timestamp
}).

-record(aether_subscriber, {
    subscriber_id,  % binary() - primary key
    cell_id,        % binary()
    revision,       % integer() - incremented on cell change
    login           % binary() - back-reference to user
}).

-record(aether_handover, {
    handover_id,        % binary() - primary key
    subscriber_id,      % binary()
    source_cell_id,     % binary()
    target_cell_id,     % binary()
    idempotency_key,    % binary()
    status,             % pending | committed | failed
    created_at,         % integer() - unix timestamp
    completed_at        % integer() | undefined - unix timestamp
}).

-record(aether_upgrade_status, {release, phase}).

-define(AETHER_UPGRADE_DEADLINE_MS, 10000).
-define(AETHER_UPGRADE_TRANSITION, {aether_upgrade, transition}).
-define(AETHER_UPGRADE_STATUS, {aether_upgrade, status}).

-endif.
