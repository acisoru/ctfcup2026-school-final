-- Clerk office schema. Executed by deploy/install.sh as the radio_app role.
CREATE TABLE IF NOT EXISTS correspondents (
    id serial PRIMARY KEY,
    login text UNIQUE NOT NULL,
    pin_hash text NOT NULL,
    phone text,
    created timestamptz DEFAULT now()
);

ALTER TABLE correspondents ADD COLUMN IF NOT EXISTS phone text;

CREATE TABLE IF NOT EXISTS requests (
    id text PRIMARY KEY,
    correspondent integer REFERENCES correspondents(id),
    title text,
    box text,
    ingested boolean DEFAULT false,
    ts timestamptz DEFAULT now()
);

CREATE TABLE IF NOT EXISTS schedules (
    id serial PRIMARY KEY,
    title text,
    file_id text UNIQUE,
    body bytea,
    correspondent integer REFERENCES correspondents(id),
    ts timestamptz DEFAULT now()
);

ALTER TABLE schedules ADD COLUMN IF NOT EXISTS correspondent integer REFERENCES correspondents(id);
ALTER TABLE schedules ADD COLUMN IF NOT EXISTS file_id text;

CREATE TABLE IF NOT EXISTS secret_locker (
    id serial PRIMARY KEY,
    note bytea,
    correspondent integer REFERENCES correspondents(id),
    keywords text
);

CREATE TABLE IF NOT EXISTS stations (
    id serial PRIMARY KEY,
    name text UNIQUE NOT NULL,
    ident bytea NOT NULL,
    correspondent integer REFERENCES correspondents(id),
    label text,
    created timestamptz DEFAULT now()
);

ALTER TABLE stations ADD COLUMN IF NOT EXISTS label text;

ALTER TABLE secret_locker ADD COLUMN IF NOT EXISTS correspondent integer REFERENCES correspondents(id);
ALTER TABLE secret_locker ADD COLUMN IF NOT EXISTS keywords text;
