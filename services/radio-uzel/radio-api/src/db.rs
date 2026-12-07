use postgres::{Client, NoTls};
use std::sync::Mutex;

pub struct Db {
    pub conn: Mutex<Client>,
    pub dsn: String,
}

impl Db {
    pub fn connect(dsn: &str) -> Result<Db, String> {
        let mut client = Client::connect(dsn, NoTls).map_err(|e| e.to_string())?;
        client
            .batch_execute(
                "CREATE TABLE IF NOT EXISTS correspondents (id serial PRIMARY KEY, login text UNIQUE NOT NULL, pin_hash text NOT NULL, created timestamptz DEFAULT now());
                 CREATE TABLE IF NOT EXISTS requests (id text PRIMARY KEY, correspondent integer REFERENCES correspondents(id), title text, box text, ingested boolean DEFAULT false, ts timestamptz DEFAULT now());
                 CREATE TABLE IF NOT EXISTS schedules (id serial PRIMARY KEY, title text, body bytea, correspondent integer REFERENCES correspondents(id), ts timestamptz DEFAULT now());
                CREATE TABLE IF NOT EXISTS secret_locker (id serial PRIMARY KEY, note bytea, correspondent integer REFERENCES correspondents(id), keywords text);
                CREATE TABLE IF NOT EXISTS stations (id serial PRIMARY KEY, name text UNIQUE NOT NULL, ident bytea NOT NULL, correspondent integer REFERENCES correspondents(id), label text, created timestamptz DEFAULT now());
                ALTER TABLE stations ADD COLUMN IF NOT EXISTS label text;",
            )
            .map_err(|e| e.to_string())?;
        Ok(Db { conn: Mutex::new(client), dsn: dsn.to_string() })
    }

    pub fn reconnect(&self) -> bool {
        let mut guard = self.conn.lock().unwrap();
        match Client::connect(&self.dsn, NoTls) {
            Ok(c) => {
                *guard = c;
                true
            }
            Err(_) => false,
        }
    }
}
