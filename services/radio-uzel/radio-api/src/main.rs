mod core;
mod crypto;
mod db;
mod http;

use base64::Engine;
use http::{Request, Response};
use postgres::types::ToSql;
use rand::Rng;
use serde_json::json;
use std::env;
use std::fs;
use std::path::Path;
use std::sync::Mutex;
use std::sync::Arc;

const INDEX_HTML: &str = include_str!("../static/index.html");

struct Cfg {
    listen: String,
    home: String,
    spool: String,
    socket: String,
    pg_dsn: String,
    hmac_secret: String,
}

impl Cfg {
    fn from_env() -> Cfg {
        Cfg {
            listen: env::var("RADIO_LISTEN").unwrap_or_else(|_| "0.0.0.0:8080".into()),
            home: env::var("RADIO_HOME").unwrap_or_else(|_| "/var/lib/radio".into()),
            spool: env::var("RADIO_SPOOL").unwrap_or_else(|_| "/var/spool/radio/inbox".into()),
            socket: env::var("RADIO_CORE_SOCKET").unwrap_or_else(|_| "/run/radio/core.sock".into()),
            pg_dsn: env::var("RADIO_PG_DSN").unwrap_or_else(|_| {
                "host=/var/run/postgresql user=radio_app password=radio_app dbname=radio".into()
            }),
            hmac_secret: env::var("RADIO_HMAC_SECRET").unwrap_or_else(|_| "radio-hmac-v1".into()),
        }
    }
}

struct App {
    cfg: Cfg,
    db: db::Db,
    secrets: crypto::SecretBox,
    tx_mutex: Mutex<()>,
}

fn err_json(status: u16, msg: &str) -> Response {
    Response::json(status, json!({"error": msg}))
}

fn parse_basic_auth(req: &Request) -> Option<(String, String)> {
    let auth = req.headers.iter().find(|(k, _)| k == "authorization")?.1.clone();
    let rest = auth.strip_prefix("Basic ")?;
    let decoded = base64::engine::general_purpose::STANDARD.decode(rest).ok()?;
    let s = String::from_utf8(decoded).ok()?;
    let (l, p) = s.split_once(':')?;
    Some((l.to_string(), p.to_string()))
}

fn correspondent_id(app: &App, req: &Request) -> Result<i32, Response> {
    let (login, pin) = parse_basic_auth(req).ok_or_else(|| err_json(401, "auth required"))?;
    let hash = crypto::pin_hash(&app.cfg.hmac_secret, &login, &pin);
    let rows = db_call(app, |c| {
        c.query("SELECT id FROM correspondents WHERE login=$1 AND pin_hash=$2", &[&login, &hash])
    })
        .map_err(|_| err_json(500, "db error"))?;
    rows.first()
        .map(|r| r.get(0))
        .ok_or_else(|| err_json(401, "bad credentials"))
}

fn strict_box_name(b: &str) -> bool {
    !b.is_empty()
        && b.len() <= 64
        && !b.contains("..")
        && !b.starts_with('/')
        && b.bytes().all(|c| c.is_ascii_alphanumeric() || c == b'_' || c == b'-' || c == b'/' )
}

fn checked_box(raw: &str) -> Result<String, Response> {
    let lowered = raw.to_ascii_lowercase();
    if lowered.contains("../") || lowered.contains("..%2f") || lowered.contains("..%5c") {
        return Err(err_json(400, "bad box"));
    }
    Ok(raw.to_string())
}

fn strict_station_name(name: &str) -> bool {
    name.len() == 16 && name.bytes().all(|c| c.is_ascii_alphanumeric())
}

fn decode_profile(profile: &str) -> Option<[u8; 16]> {
    if profile.len() != 32 {
        return None;
    }
    let mut out = [0u8; 16];
    for (i, item) in out.iter_mut().enumerate() {
        let h = profile.as_bytes().get(i * 2).copied()?;
        let l = profile.as_bytes().get(i * 2 + 1).copied()?;
        let hv = (h as char).to_digit(16)?;
        let lv = (l as char).to_digit(16)?;
        *item = (hv * 16 + lv) as u8;
    }
    Some(out)
}

fn core_err() -> Response {
    err_json(502, "core unavailable")
}

fn db_call<T>(
    app: &App,
    mut f: impl FnMut(&mut postgres::Client) -> std::result::Result<T, postgres::Error>,
) -> std::result::Result<T, postgres::Error> {
    let result = {
        let mut c = app.db.conn.lock().unwrap();
        f(&mut c)
    };
    match result {
        Ok(v) => Ok(v),
        Err(e) => {
            if e.is_closed() && app.db.reconnect() {
                let mut c = app.db.conn.lock().unwrap();
                return f(&mut c);
            }
            Err(e)
        }
    }
}

fn rand_id() -> String {
    let mut b = [0u8; 8];
    rand::thread_rng().fill(&mut b);
    b.iter().map(|x| format!("{:02x}", x)).collect()
}

fn handle_register(app: &App, req: &Request) -> Response {
    let v: serde_json::Value = match serde_json::from_slice(&req.body) {
        Ok(v) => v,
        Err(_) => return err_json(400, "bad json"),
    };
    let login = v["login"].as_str().unwrap_or("").trim().to_string();
    let pin = v["pin"].as_str().unwrap_or("").to_string();
    let phone = v["phone"].as_str().unwrap_or("").trim().to_string();
    if login.len() < 3 || login.len() > 32
        || !login.bytes().all(|c| c.is_ascii_alphanumeric() || c == b'_' || c == b'-')
    {
        return err_json(400, "bad login");
    }
    if pin.len() < 4 || pin.len() > 64 {
        return err_json(400, "bad pin");
    }
    if phone.len() < 5 || phone.len() > 32
        || !phone.bytes().all(|c| c.is_ascii_digit())
    {
        return err_json(400, "bad phone");
    }
    let hash = crypto::pin_hash(&app.cfg.hmac_secret, &login, &pin);
    match db_call(app, |c| {
        c.query_one(
            "INSERT INTO correspondents (login, pin_hash, phone) VALUES ($1,$2,$3) RETURNING id",
            &[&login, &hash, &phone],
        )
    }) {
        Ok(row) => Response::json(201, json!({"id": row.get::<_, i32>(0), "login": login})),
        Err(_) => err_json(409, "login exists"),
    }
}

fn handle_put_message(app: &App, req: &Request) -> Response {
    let corr = match correspondent_id(app, req) {
        Ok(id) => id,
        Err(e) => return e,
    };

    let v: serde_json::Value = match serde_json::from_slice(&req.body) {
        Ok(v) => v,
        Err(_) => return err_json(400, "bad json"),
    };

    if let Some(rvm_b64) = v["rvm_b64"].as_str() {
        let bytes = match base64::engine::general_purpose::STANDARD.decode(rvm_b64) {
            Ok(b) => b,
            Err(_) => return err_json(400, "bad base64"),
        };
        if bytes.len() > 2 * 1024 * 1024 || bytes.len() < 4 {
            return err_json(400, "bad size");
        }
        let request_dir = format!("{}/{}", app.cfg.spool, rand_id());
        if fs::create_dir_all(&request_dir).is_err() {
            return err_json(500, "spool mkdir failed");
        }
        let name = format!("api-{}.rvm", rand_id());
        let path = Path::new(&request_dir).join(&name);
        if fs::write(&path, &bytes).is_err() {
            let _ = fs::remove_dir_all(&request_dir);
            return err_json(500, "spool write failed");
        }
        let mut spool = request_dir.clone().into_bytes();
        spool.push(0);
        let resp = match core::cmd(&app.cfg.socket, core::MSG_INGEST, &spool) {
            Ok(r) => r,
            Err(_) => {
                let _ = fs::remove_dir_all(&request_dir);
                return core_err();
            }
        };
        let _ = fs::remove_dir_all(&request_dir);
        if resp.first() != Some(&0) {
            return err_json(400, "ingest failed");
        }
        let count = u32::from_le_bytes([resp[1], resp[2], resp[3], resp[4]]) as usize;
        let mut ids = Vec::new();
        for i in 0..count {
            let off = 5 + i * 16;
            if off + 16 > resp.len() {
                break;
            }
            let id = String::from_utf8_lossy(&resp[off..off + 16]).into_owned();
            let _ = db_call(app, |c| {
                c.execute(
                    "INSERT INTO requests (id, correspondent, title, box, ingested) VALUES ($1,$2,'',NULL,true)",
                    &[&id, &corr],
                )
            });
            ids.push(id);
        }
        return Response::json(201, json!({"ingested": count, "ids": ids}));
    }

    let title = v["title"].as_str().unwrap_or("");
    let transcript = v["transcript"].as_str().unwrap_or("");
    let audio_b64 = v["audio_b64"].as_str().unwrap_or("");
    let audio = match base64::engine::general_purpose::STANDARD.decode(audio_b64) {
        Ok(a) => a,
        Err(_) => return err_json(400, "bad audio"),
    };
    if title.is_empty() || title.len() > 255 || audio.len() > 64 * 1024 {
        return err_json(400, "bad message");
    }
    let (target, box_name) = match v["box"].as_str() {
        Some(b) => {
            if !strict_box_name(b) {
                return err_json(400, "bad box");
            }
            let core_box = format!("{}/{}", corr, b);
            let dir = format!("{}/boxes/{}", app.cfg.home, core_box);
            if fs::create_dir_all(&dir).is_err() {
                return err_json(500, "mkdir failed");
            }
            (1u8, core_box)
        }
        None => (0u8, String::new()),
    };

    let mut p = Vec::with_capacity(4 + title.len() + 2 + audio.len());
    p.push(target);
    p.push(box_name.len() as u8);
    p.extend_from_slice(box_name.as_bytes());
    p.push(title.len() as u8);
    p.extend_from_slice(title.as_bytes());
    p.extend_from_slice(&(audio.len() as u16).to_le_bytes());
    p.extend_from_slice(&audio);

    let resp = match core::cmd(&app.cfg.socket, core::MSG_PUT, &p) {
        Ok(r) => r,
        Err(_) => return core_err(),
    };
    if resp.first() != Some(&0) || resp.len() < 17 {
        return err_json(400, "core rejected message");
    }
    let id = String::from_utf8_lossy(&resp[1..17]).into_owned();
    let db_title = title.chars().take(200).collect::<String>();
    let box_db: Option<&str> = if box_name.is_empty() { None } else { Some(&box_name) };
    let params: [&(dyn ToSql + Sync); 5] = [&id, &corr, &db_title, &box_db, &true];
    if db_call(app, |c| {
        c.execute("INSERT INTO requests (id, correspondent, title, box, ingested) VALUES ($1,$2,$3,$4,$5)", &params)
    })
    .is_err()
    {
        return err_json(500, "db insert failed");
    }
    let phone: Option<String> = db_call(app, |c| {
        c.query_opt("SELECT phone FROM correspondents WHERE id=$1", &[&corr])
    })
    .ok()
    .flatten()
    .map(|r| r.get(0));
    if let Some(phone) = phone {
        let dir = format!("{}/phone/{}", app.cfg.home, phone);
        if fs::create_dir_all(&dir).is_err() {
            return err_json(500, "phone mailbox mkdir failed");
        }
        let transcript_content = if transcript.is_empty() { title } else { transcript };
        if fs::write(format!("{}/{}.txt", dir, id), transcript_content.as_bytes()).is_err() {
            return err_json(500, "phone mailbox write failed");
        }
        if fs::write(format!("{}/latest.txt", dir), transcript_content.as_bytes()).is_err() {
            return err_json(500, "phone mailbox latest write failed");
        }
        if box_name.is_empty() {
            let global_phone_dir = format!("{}/phone", app.cfg.home);
            if fs::create_dir_all(&global_phone_dir).is_err() {
                return err_json(500, "phone global mkdir failed");
            }
            if fs::write(format!("{}/latest.txt", global_phone_dir), transcript_content.as_bytes()).is_err() {
                return err_json(500, "phone global latest write failed");
            }
        }
    }
    if fs::write(format!("{}/mail/{}.txt", app.cfg.home, id), title.as_bytes()).is_err() {
        return err_json(500, "mail transcript write failed");
    }
    if box_name.is_empty() {
        if fs::write(format!("{}/mail/latest.txt", app.cfg.home), title.as_bytes()).is_err() {
            return err_json(500, "latest transcript write failed");
        }
        let _ = fs::copy(
            format!("{}/mail/{}.rvm", app.cfg.home, id),
            format!("{}/mail/latest.rvm", app.cfg.home),
        );
    }
    Response::json(201, json!({"id": id}))
}

fn message_path(app: &App, _corr: i32, id: &str, box_name: Option<&str>) -> String {
    match box_name {
        Some(b) => format!("{}/boxes/{}/{}.rvm", app.cfg.home, b, id),
        None => format!("{}/mail/{}.rvm", app.cfg.home, id),
    }
}

fn handle_get_message(app: &App, req: &Request, id: &str) -> Response {
    if id.is_empty() || !id.bytes().all(|c| c.is_ascii_hexdigit()) || id.len() > 32 {
        return err_json(400, "bad id");
    }
    let corr = match correspondent_id(app, req) {
        Ok(c) => c,
        Err(e) => return e,
    };
    let box_name = match db_call(app, |c| {
        c.query_opt("SELECT box FROM requests WHERE id=$1 AND correspondent=$2", &[&id, &corr])
    })
    .ok()
    .flatten()
    {
        Some(r) => r.get::<_, Option<String>>(0),
        None => return err_json(404, "not found"),
    };
    let path = message_path(app, corr, id, box_name.as_deref());
    let mut path_bytes = path.into_bytes();
    path_bytes.push(0);
    let resp = match core::cmd(&app.cfg.socket, core::MSG_GET, &path_bytes) {
        Ok(r) => r,
        Err(_) => return core_err(),
    };
    if resp.first() != Some(&0) || resp.len() < 2 {
        return err_json(404, "not found");
    }
    let tl = resp[1] as usize;
    if resp.len() < 2 + tl + 2 {
        return err_json(500, "core protocol error");
    }
    let title = String::from_utf8_lossy(&resp[2..2 + tl]).into_owned();
    let alen = u16::from_le_bytes([resp[2 + tl], resp[3 + tl]]) as usize;
    if resp.len() < 4 + tl + alen {
        return err_json(500, "core protocol error");
    }
    let audio_b64 = base64::engine::general_purpose::STANDARD.encode(&resp[4 + tl..4 + tl + alen]);
    Response::json(200, json!({"id": id, "title": title, "audio_b64": audio_b64}))
}

fn handle_get_transcript(app: &App, req: &Request, id: &str) -> Response {
    if id.is_empty() || !id.bytes().all(|c| c.is_ascii_hexdigit()) || id.len() > 32 {
        return err_json(400, "bad id");
    }
    let corr = match correspondent_id(app, req) {
        Ok(c) => c,
        Err(e) => return e,
    };
    let row = match db_call(app, |c| {
        c.query_opt(
            "SELECT r.box, c.phone FROM requests r JOIN correspondents c ON c.id=r.correspondent WHERE r.id=$1 AND r.correspondent=$2",
            &[&id, &corr],
        )
    })
    .ok()
    .flatten()
    {
        Some(r) => (r.get::<_, Option<String>>(0), r.get::<_, String>(1)),
        None => return err_json(404, "not found"),
    };
    let (box_name, phone) = row;
    let transcript_path = match box_name.as_deref() {
        Some(_) => format!("{}/phone/{}/{}.txt", app.cfg.home, phone, id),
        None => format!("{}/phone/{}/{}.txt", app.cfg.home, phone, id),
    };
    match fs::read_to_string(transcript_path) {
        Ok(transcript) => Response::json(200, json!({"id": id, "transcript": transcript})),
        Err(_) => err_json(404, "not found"),
    }
}

fn handle_inbox(app: &App, req: &Request) -> Response {
    let corr = match correspondent_id(app, req) {
        Ok(c) => c,
        Err(e) => return e,
    };
    let raw = match req.query.get("box") {
        Some(b) => b.clone(),
        None => return err_json(400, "box required"),
    };
    let box_name = match checked_box(&raw) {
        Ok(b) => b,
        Err(e) => return e,
    };
    let dir = format!("{}/boxes/{}/{}", app.cfg.home, corr, box_name);
    let mut dir_bytes = dir.into_bytes();
    dir_bytes.push(0);
    let resp = match core::cmd(&app.cfg.socket, core::MSG_LIST, &dir_bytes) {
        Ok(r) => r,
        Err(_) => return core_err(),
    };
    if resp.first() != Some(&0) {
        return err_json(400, "bad box");
    }
    let items: Vec<serde_json::Value> = core::parse_list(&resp)
        .into_iter()
        .map(|e| json!({"id": e.id, "title": e.title, "size": e.size}))
        .collect();
    Response::json(200, json!({"box": box_name, "items": items}))
}

fn handle_inbox_audio(app: &App, req: &Request, id: &str) -> Response {
    let corr = match correspondent_id(app, req) {
        Ok(c) => c,
        Err(e) => return e,
    };
    if id.is_empty() || !id.bytes().all(|c| c.is_ascii_hexdigit()) || id.len() > 32 {
        return err_json(400, "bad id");
    }
    let raw = match req.query.get("box") {
        Some(b) => b.clone(),
        None => return err_json(400, "box required"),
    };
    let box_name = match checked_box(&raw) {
        Ok(b) => b,
        Err(e) => return e,
    };
    let path = format!("{}/boxes/{}/{}/{}.rvm", app.cfg.home, corr, box_name, id);
    match fs::read(&path) {
        Ok(b) => Response::bytes(200, "application/octet-stream", b),
        Err(_) => err_json(404, "not found"),
    }
}

fn handle_schedule_upload(app: &App, req: &Request) -> Response {
    let corr = match correspondent_id(app, req) {
        Ok(c) => c,
        Err(e) => return e,
    };
    if req.body.is_empty() || req.body.len() > 1024 * 1024 {
        return err_json(400, "bad size");
    }
    let resp = match core::cmd(&app.cfg.socket, core::MSG_PLST, &req.body) {
        Ok(r) => r,
        Err(_) => return core_err(),
    };
    if resp.first() != Some(&0) || resp.len() < 17 {
        return err_json(400, "bad plst");
    }
    let id = String::from_utf8_lossy(&resp[1..17]).into_owned();
    let title = format!("prog-{}", &id[..8.min(id.len())]);
    if db_call(app, |c| {
        c.execute(
            "INSERT INTO schedules (title, file_id, body, correspondent) VALUES ($1,$2,$3,$4)",
            &[&title, &id, &req.body, &corr],
        )
    })
        .is_err()
    {
        return err_json(500, "db insert failed");
    }
    let latest_schedule = format!("{}/sched/latest.plst", app.cfg.home);
    let _ = fs::write(&latest_schedule, &req.body);
    Response::json(201, json!({"id": id, "title": title}))
}

fn handle_schedule_list(app: &App, req: &Request) -> Response {
    if correspondent_id(app, req).is_err() {
        return err_json(401, "auth required");
    }
    let rows = match db_call(app, |c| {
        c.query(
            "SELECT file_id, title FROM schedules ORDER BY id DESC LIMIT 64",
            &[],
        )
    }) {
        Ok(r) => r,
        Err(_) => return err_json(500, "db error"),
    };
    let items: Vec<serde_json::Value> = rows
        .iter()
        .map(|r| {
            let file_id: String = r.get(0);
            let title: String = r.get(1);
            json!({"id": file_id, "title": title})
        })
        .collect();
    Response::json(200, json!({"items": items}))
}

fn handle_schedule_get(app: &App, req: &Request, id: &str) -> Response {
    let corr = match correspondent_id(app, req) {
        Ok(c) => c,
        Err(e) => return e,
    };
    let row = db_call(app, |c| {
        c.query_opt(
            "SELECT title, body FROM schedules WHERE file_id=$1 AND correspondent=$2",
            &[&id, &corr],
        )
    })
    .ok()
    .flatten();
    match row {
        Some(r) => {
            let title: String = r.get(0);
            let body: Vec<u8> = r.get(1);
            Response::json(200, json!({
                "id": id,
                "title": title,
                "body_b64": base64::engine::general_purpose::STANDARD.encode(body)
            }))
        }
        None => err_json(404, "not found"),
    }
}

fn handle_ident_put(app: &App, req: &Request) -> Response {
    if let Err(e) = correspondent_id(app, req) {
        return e;
    }
    let body = req.body.trim_ascii();
    if body.is_empty() || body.len() > 128 {
        return err_json(400, "bad ident");
    }
    let raw_ident = {
        let _guard = app.tx_mutex.lock().unwrap();
        let resp = match core::cmd(&app.cfg.socket, core::MSG_SET_TX, &body) {
            Ok(r) => r,
            Err(_) => return core_err(),
        };
        if resp.first() != Some(&0) {
            return err_json(500, "txmon rejected ident");
        }
        let raw_resp = core::cmd(&app.cfg.socket, core::MSG_GET_RAW_TX, &[]);
        match raw_resp {
            Ok(r) if r.first() == Some(&0) && r.len() >= 2 => {
                let n = r[1] as usize;
                Some(String::from_utf8_lossy(&r[2..2 + n.min(r.len() - 2)]).into_owned())
            }
            _ => None,
        }
    };
    Response::json(200, json!({"ok": true, "ident_len": body.len(), "raw_ident": raw_ident}))
}

fn handle_ident_get(app: &App, req: &Request) -> Response {
    if let Err(e) = correspondent_id(app, req) {
        return e;
    }
    let resp = match core::cmd(&app.cfg.socket, core::MSG_GET_TX, &[]) {
        Ok(r) => r,
        Err(_) => return core_err(),
    };
    if resp.first() != Some(&0) || resp.len() < 4 {
        return err_json(500, "core protocol error");
    }
    let n = resp[1] as usize;
    let onair = String::from_utf8_lossy(&resp[2..2 + n.min(resp.len() - 2)]).into_owned();
    let ident_len = if resp.len() >= 4 + n {
        u16::from_le_bytes([resp[2 + n], resp[3 + n]])
    } else {
        0
    };
    Response::json(200, json!({"onair": onair, "ident_len": ident_len}))
}

fn handle_stats(app: &App) -> Response {
    let resp = match core::cmd(&app.cfg.socket, core::MSG_STATS, &[]) {
        Ok(r) => r,
        Err(_) => return core_err(),
    };
    if resp.first() != Some(&0) || resp.len() < 1 + 48 {
        return err_json(500, "core protocol error");
    }
    let s = &resp[1..];
    let u32le = |o: usize| u32::from_le_bytes([s[o], s[o + 1], s[o + 2], s[o + 3]]);
    let u64le = |o: usize| {
        let mut b = [0u8; 8];
        b.copy_from_slice(&s[o..o + 8]);
        u64::from_le_bytes(b)
    };
    Response::json(
        200,
        json!({
            "state": u32le(0), "freq_khz": u32le(4), "power_w": u32le(8),
            "swr": u32le(12), "temp_c": u32le(16), "uptime_ms": u64le(24),
            "pad_hex": s[32..56].iter().map(|b| format!("{:02x}", b)).collect::<String>(),
        }),
    )
}

fn handle_station_put(app: &App, req: &Request) -> Response {
    let corr = match correspondent_id(app, req) {
        Ok(id) => id,
        Err(e) => return e,
    };
    let v: serde_json::Value = match serde_json::from_slice(&req.body) {
        Ok(v) => v,
        Err(_) => return err_json(400, "bad json"),
    };
    let name = v["name"].as_str().unwrap_or("").to_string();
    let ident = v["ident"].as_str().unwrap_or("").as_bytes().to_vec();
    if !strict_station_name(&name) {
        return err_json(400, "bad station name");
    }
    if ident.is_empty() || ident.len() > 128 {
        return err_json(400, "bad station ident");
    }
    let blob = app.secrets.seal(&ident);
    let row = db_call(app, |c| {
        c.query_one(
            "INSERT INTO stations (name, ident, correspondent) VALUES ($1,$2,$3) RETURNING id",
            &[&name, &blob, &corr],
        )
    });
    if row.is_err() {
        return err_json(409, "station exists");
    }
    let mut payload = Vec::with_capacity(16 + 2 + ident.len());
    payload.extend_from_slice(name.as_bytes());
    payload.extend_from_slice(&(ident.len() as u16).to_le_bytes());
    payload.extend_from_slice(&ident);
    let _guard = app.tx_mutex.lock().unwrap();
    let resp = match core::cmd(&app.cfg.socket, core::MSG_STATION_SET, &payload) {
        Ok(r) => r,
        Err(_) => return core_err(),
    };
    if resp.first() != Some(&0) {
        return err_json(500, "core rejected station");
    }
    Response::json(201, json!({"ok": true, "name": name}))
}

fn handle_station_get(app: &App, req: &Request, name: &str) -> Response {
    let corr = match correspondent_id(app, req) {
        Ok(id) => id,
        Err(e) => return e,
    };
    let row = db_call(app, |c| {
        c.query_opt(
            "SELECT ident, COALESCE(label, name) FROM stations WHERE name=$1 AND correspondent=$2",
            &[&name, &corr],
        )
    })
    .ok()
    .flatten();
    let (blob, label): (Vec<u8>, String) = match row {
        Some(r) => (r.get(0), r.get(1)),
        None => return err_json(404, "not found"),
    };
    let ident = match app.secrets.open(&blob) {
        Some(v) => v,
        None => return err_json(500, "decrypt failed"),
    };
    let ident = String::from_utf8_lossy(&ident).into_owned();
    Response::json(200, json!({"name": name, "label": label, "ident": ident}))
}

fn handle_station_label(app: &App, req: &Request, name: &str) -> Response {
    let corr = match correspondent_id(app, req) {
        Ok(id) => id,
        Err(e) => return e,
    };
    let v: serde_json::Value = match serde_json::from_slice(&req.body) {
        Ok(v) => v,
        Err(_) => return err_json(400, "bad json"),
    };
    let label = v["label"].as_str().unwrap_or("").trim().to_string();
    if label.is_empty() || label.len() > 256 {
        return err_json(400, "bad label");
    }
    let station = db_call(app, |c| {
        c.query_opt(
            "SELECT id FROM stations WHERE name=$1 AND correspondent=$2",
            &[&name, &corr],
        )
    })
    .ok()
    .flatten();
    if station.is_none() {
        return err_json(404, "not found");
    }
    let payload = label.as_bytes().to_vec();
    let _guard = app.tx_mutex.lock().unwrap();
    let resp = match core::cmd(&app.cfg.socket, core::MSG_SET_NAME, &payload) {
        Ok(r) => r,
        Err(_) => return core_err(),
    };
    if resp.first() != Some(&0) {
        return err_json(500, "core rejected label");
    }
    let updated = db_call(app, |c| {
        c.execute(
            "UPDATE stations SET label=$1 WHERE name=$2 AND correspondent=$3",
            &[&label, &name, &corr],
        )
    });
    if updated.is_err() {
        return err_json(500, "db update failed");
    }
    Response::json(200, json!({"ok": true}))
}

fn handle_stations_list(app: &App, req: &Request) -> Response {
    if correspondent_id(app, req).is_err() {
        return err_json(401, "auth required");
    }
    let rows = match db_call(app, |c| {
        c.query("SELECT name FROM stations ORDER BY created DESC LIMIT 128", &[])
    }) {
        Ok(r) => r,
        Err(_) => return err_json(500, "db error"),
    };
    let names: Vec<String> = rows.iter().map(|r| r.get(0)).collect();
    Response::json(200, json!({"items": names}))
}

fn handle_station_tune(app: &App, req: &Request, name: &str) -> Response {
    if correspondent_id(app, req).is_err() {
        return err_json(401, "auth required");
    }
    let v: serde_json::Value = match serde_json::from_slice(&req.body) {
        Ok(v) => v,
        Err(_) => return err_json(400, "bad json"),
    };
    let profile = match decode_profile(v["profile"].as_str().unwrap_or("")) {
        Some(p) => p,
        None => return err_json(400, "bad profile"),
    };
    let block = match v["block"].as_u64() {
        Some(n) if n < 8 => n as u8,
        _ => return err_json(400, "bad block"),
    };
    let row = db_call(app, |c| {
        c.query_opt("SELECT ident FROM stations WHERE name=$1", &[&name])
    })
    .ok()
    .flatten();
    let blob: Vec<u8> = match row {
        Some(r) => r.get(0),
        None => return err_json(404, "not found"),
    };
    let ident = match app.secrets.open(&blob) {
        Some(v) => v,
        None => return err_json(500, "decrypt failed"),
    };
    if ident.len() > 128 {
        return err_json(500, "station too large");
    }
    let mut payload = Vec::with_capacity(16 + 16 + 1 + 2 + ident.len());
    payload.extend_from_slice(name.as_bytes());
    payload.extend_from_slice(&profile);
    payload.push(block);
    payload.extend_from_slice(&(ident.len() as u16).to_le_bytes());
    payload.extend_from_slice(&ident);
    let _guard = app.tx_mutex.lock().unwrap();
    let resp = match core::cmd(&app.cfg.socket, core::MSG_STATION_TUNE, &payload) {
        Ok(r) => r,
        Err(_) => return core_err(),
    };
    if resp.first() != Some(&0) || resp.len() < 17 {
        return err_json(500, "core rejected tune");
    }
    Response::json(
        200,
        json!({
            "name": name,
            "block": block,
            "telemetry_b64": base64::engine::general_purpose::STANDARD.encode(&resp[1..17]),
        }),
    )
}

fn handle_air_put(app: &App, req: &Request) -> Response {
    if let Err(e) = correspondent_id(app, req) {
        return e;
    }

    let v: serde_json::Value = match serde_json::from_slice(&req.body) {
        Ok(v) => v,
        Err(_) => return err_json(400, "bad json"),
    };

    let title = v["title"].as_str().unwrap_or("").trim().to_string();
    let audio_b64 = v["audio_b64"].as_str().unwrap_or("");
    let audio = match base64::engine::general_purpose::STANDARD.decode(audio_b64) {
        Ok(a) => a,
        Err(_) => return err_json(400, "bad audio"),
    };

    if title.is_empty() || title.len() > 255 {
        return err_json(400, "bad title");
    }
    if audio.len() < 44 || audio.len() > 6 * 1024 * 1024 {
        return err_json(400, "bad audio size");
    }
    if &audio[0..4] != b"RIFF" || &audio[8..12] != b"WAVE" {
        return err_json(400, "wav required");
    }

    let air_dir = format!("{}/air", app.cfg.home);
    if fs::create_dir_all(&air_dir).is_err() {
        return err_json(500, "air mkdir failed");
    }

    let audio_tmp_name = rand_id();
    let title_tmp_name = rand_id();
    let tmp_audio = format!("{}/{}.wav.tmp", air_dir, audio_tmp_name);
    let final_audio = format!("{}/current.wav", air_dir);
    let tmp_title = format!("{}/{}.txt.tmp", air_dir, title_tmp_name);
    let final_title = format!("{}/current.txt", air_dir);

    if fs::write(&tmp_audio, &audio).is_err() {
        return err_json(500, "air write failed");
    }
    if fs::write(&tmp_title, title.as_bytes()).is_err() {
        let _ = fs::remove_file(&tmp_audio);
        return err_json(500, "air title write failed");
    }
    if fs::rename(&tmp_audio, &final_audio).is_err() {
        return err_json(500, "air rename failed");
    }
    if fs::rename(&tmp_title, &final_title).is_err() {
        return err_json(500, "air title rename failed");
    }

    Response::json(200, json!({
        "ok": true,
        "title": title,
        "size": audio.len()
    }))
}

fn handle_air_get(app: &App, req: &Request) -> Response {
    if let Err(e) = correspondent_id(app, req) {
        return e;
    }

    let final_audio = format!("{}/air/current.wav", app.cfg.home);
    let final_title = format!("{}/air/current.txt", app.cfg.home);

    let metadata = match fs::metadata(&final_audio) {
        Ok(m) => m,
        Err(_) => return err_json(404, "not found"),
    };
    let title = fs::read_to_string(&final_title).unwrap_or_else(|_| "carrier".into());

    Response::json(200, json!({
        "title": title,
        "size": metadata.len()
    }))
}

fn handle_directive_put(app: &App, req: &Request) -> Response {
    let corr = match correspondent_id(app, req) {
        Ok(c) => c,
        Err(e) => return e,
    };
    let v: serde_json::Value = match serde_json::from_slice(&req.body) {
        Ok(v) => v,
        Err(_) => return err_json(400, "bad json"),
    };
    let content = v["content"].as_str().unwrap_or("");
    let classification = v["classification"].as_str().unwrap_or("internal");
    let keywords = v["keywords"].as_str().unwrap_or("");
    if content.is_empty() || content.len() > 4096 {
        return err_json(400, "bad content");
    }
    if keywords.is_empty() || keywords.len() > 256 {
        return err_json(400, "bad keywords");
    }
    if !["internal", "secret", "top_secret"].contains(&classification) {
        return err_json(400, "bad classification");
    }
    let blob = app.secrets.seal(content.as_bytes());
    let row = db_call(app, |c| {
        c.query_one(
            "INSERT INTO secret_locker (note, correspondent, keywords) VALUES ($1,$2,$3) RETURNING id",
            &[&blob, &corr, &keywords],
        )
    });
    match row {
        Ok(r) => Response::json(201, json!({"id": r.get::<_, i32>(0), "classification": classification})),
        Err(_) => err_json(500, "db insert failed"),
    }
}

fn handle_directive_get(app: &App, req: &Request, id: &str) -> Response {
    let corr = match correspondent_id(app, req) {
        Ok(c) => c,
        Err(e) => return e,
    };
    let id: i32 = match id.parse() {
        Ok(i) => i,
        Err(_) => return err_json(400, "bad id"),
    };
    let row = db_call(app, |c| {
        c.query_opt(
            "SELECT note FROM secret_locker WHERE id=$1 AND correspondent=$2",
            &[&id, &corr],
        )
    })
        .ok()
        .flatten();
    let blob: Vec<u8> = match row {
        Some(r) => r.get(0),
        None => return err_json(404, "not found"),
    };
    match app.secrets.open(&blob) {
        Some(plain) => match String::from_utf8(plain) {
            Ok(content) => Response::json(200, json!({"id": id, "content": content})),
            Err(_) => err_json(500, "decrypt failed"),
        },
        None => err_json(500, "decrypt failed"),
    }
}

fn handle_directive_search(app: &App, req: &Request) -> Response {
    if correspondent_id(app, req).is_err() {
        return err_json(401, "auth required");
    }
    let query = match req.query.get("q") {
        Some(q) => q.clone(),
        None => return err_json(400, "query required"),
    };
    if query.is_empty() || query.len() > 256 {
        return err_json(400, "bad query");
    }
    let rows = match db_call(app, |c| {
        c.query(
            "SELECT id, note FROM secret_locker WHERE to_tsvector(keywords) @@ to_tsquery($1) ORDER BY id DESC LIMIT 64",
            &[&query],
        )
    }) {
        Ok(r) => r,
        Err(e) => {
            let message = e.as_db_error().map(|db| db.message()).unwrap_or("db error");
            return err_json(500, message);
        }
    };
    let items: Vec<serde_json::Value> = rows
        .iter()
        .map(|r| {
            let id: i32 = r.get(0);
            let note: Vec<u8> = r.get(1);
            json!({"id": id, "note_b64": base64::engine::general_purpose::STANDARD.encode(note)})
        })
        .collect();
    Response::json(200, json!({"items": items}))
}

fn route(app: &Arc<App>, req: Request) -> Response {
    let path = req.path.trim_end_matches('/');
    let segs: Vec<&str> = path.split('/').filter(|s| !s.is_empty()).collect();
    match (req.method.as_str(), segs.as_slice()) {
        ("GET", []) => Response::bytes(200, "text/html; charset=utf-8", INDEX_HTML.as_bytes().to_vec()),
        ("GET", ["index.html"]) => Response::bytes(200, "text/html; charset=utf-8", INDEX_HTML.as_bytes().to_vec()),
        ("GET", ["api", "health"]) => Response::json(200, json!({"status": "ok"})),
        ("GET", ["api", "count"]) => {
            let count: i64 = match db_call(app, |c| {
                c.query_one("SELECT count(*) as n FROM correspondents", &[])
            }) {
                Ok(r) => r.get(0),
                Err(_) => 0,
            };
            Response::json(200, json!({"users": count}))
        }
        ("POST", ["api", "register"]) => handle_register(app, &req),
        ("POST", ["api", "messages"]) => handle_put_message(app, &req),
        ("GET", ["api", "messages", id]) => handle_get_message(app, &req, id),
        ("GET", ["api", "messages", id, "transcript"]) => handle_get_transcript(app, &req, id),
        ("GET", ["api", "inbox"]) => handle_inbox(app, &req),
        ("GET", ["api", "inbox", id, "audio"]) => handle_inbox_audio(app, &req, id),
        ("POST", ["api", "schedule", "upload"]) => handle_schedule_upload(app, &req),
        ("GET", ["api", "schedule"]) => handle_schedule_list(app, &req),
        ("GET", ["api", "schedule", id]) => handle_schedule_get(app, &req, id),
        ("POST", ["api", "ident"]) => handle_ident_put(app, &req),
        ("GET", ["api", "ident"]) => handle_ident_get(app, &req),
        ("POST", ["api", "station"]) => handle_station_put(app, &req),
        ("GET", ["api", "stations"]) => handle_stations_list(app, &req),
        ("GET", ["api", "station", name]) => handle_station_get(app, &req, name),
        ("POST", ["api", "station", name, "label"]) => handle_station_label(app, &req, name),
        ("POST", ["api", "station", name, "tune"]) => handle_station_tune(app, &req, name),
        ("GET", ["api", "stats"]) => handle_stats(app),
        ("POST", ["api", "air"]) => handle_air_put(app, &req),
        ("GET", ["api", "air"]) => handle_air_get(app, &req),
        ("POST", ["api", "directives"]) => handle_directive_put(app, &req),
        ("GET", ["api", "directives", "search"]) => handle_directive_search(app, &req),
        ("GET", ["api", "directives", id]) => handle_directive_get(app, &req, id),
        _ => err_json(404, "not found"),
    }
}

fn main() {
    let cfg = Cfg::from_env();
    for d in [
        format!("{}/mail", cfg.home),
        format!("{}/boxes", cfg.home),
        format!("{}/sched", cfg.home),
        cfg.spool.clone(),
    ] {
        let _ = fs::create_dir_all(&d);
    }
    let db = match db::Db::connect(&cfg.pg_dsn) {
        Ok(d) => d,
        Err(e) => {
            eprintln!("radio-api: postgres: {}", e);
            std::process::exit(1);
        }
    };
    let secrets = crypto::SecretBox::new(&crypto::AEAD_KEY);
    let app = Arc::new(App {
        cfg,
        db,
        secrets,
        tx_mutex: Mutex::new(()),
    });
    let listen = app.cfg.listen.clone();
    println!("radio-api listening on {}", listen);
    if let Err(e) = http::serve(&listen, move |req| route(&app, req)) {
        eprintln!("radio-api: {}", e);
        std::process::exit(1);
    }
}
