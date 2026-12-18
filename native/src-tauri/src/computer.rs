// This computer, for Organizer: the side of the connected folders that runs here, so that nothing needs a terminal
// (the app does what `org files run` does: cli/lib/cmd-files.js, cli/lib/foldershare.js). The contract with the
// server is go/internal/folders/PROTOCOL.md; foldershare.rs decides what the files' answers are.
//
// Organizer never reaches this computer: the computer opens the connections and the server sends requests on them.
//   - One event stream per workspace with folders here (GET api/folders/link?ids=…): the requests ("job"), each
//     answered with one call (POST api/folders/jobs/<id>), and "gone" when a folder is disconnected from the app.
//   - One stream for the computer itself (GET api/folders/computer?host=…&pick=1): "Connect a folder" in the app
//     sends "pick" there and the system's folder dialog opens here, on this screen. So whoever got into the account
//     from elsewhere cannot connect a folder: only who is in front of this computer chooses one.
// A silence of 75 s means a dead connection (the server writes every 25 s): it is opened again, waiting 2 s, doubled
// up to 30 s; a refusal waits 60 s.
//
// The token is the person's own API token, made by the app's page from its session when the person turns sharing
// on (public/js/native.js) and kept in the system's keychain (Keychain); the list of the folders, without secrets,
// in folders.json in the app's config folder. Everything runs while the app runs: on macOS that is also with its
// window closed, until ⌘Q.
use crate::foldershare::{self, problem, Answer, Folder, Problem};
use reqwest::{header, Method, RequestBuilder, Response};
use serde::{Deserialize, Serialize};
use serde_json::{json, Value};
use std::{
    collections::{BTreeMap, HashMap, HashSet, VecDeque},
    fs,
    path::{Path, PathBuf},
    sync::{Arc, Mutex},
    time::{Duration, SystemTime, UNIX_EPOCH},
};
use tokio::{io::AsyncWriteExt, runtime::Handle, time::timeout};
use tokio_util::sync::CancellationToken;
use url::Url;

/// The server writes at least every 25 s: after this the connection is dead (e.g. after a sleep).
pub const SILENCE: Duration = Duration::from_secs(75);
const FIRST_WAIT: Duration = Duration::from_secs(2);
const MAX_WAIT: Duration = Duration::from_secs(30);
const REFUSED_WAIT: Duration = Duration::from_secs(60);
/// For the calls that are not streams (an answer, /me, registering a folder).
const CALL_TIME: Duration = Duration::from_secs(60);
const LOG_LINES: usize = 40;

/// This computer's name as the server shows it ("lab-pc must be on"): the same as `org` gives (os.hostname()
/// without ".local"), so the app and the CLI on one computer are one computer for the server.
pub fn host_name() -> String {
    let h = gethostname::gethostname().to_string_lossy().into_owned();
    h.strip_suffix(".local").unwrap_or(&h).chars().take(100).collect()
}

// ---------- what is kept on disk ----------

/// The folders of this computer connected to one server, and whether the app serves them. The token is not here:
/// it is in the keychain (Keychain).
#[derive(Serialize, Deserialize, Clone, Debug, Default)]
pub struct Account {
    pub server: String, // the base address, as servers.rs keeps it ("https://host/", with the final "/")
    #[serde(default)]
    pub user: String, // only to show whose folders these are
    #[serde(default)]
    pub enabled: bool,
    #[serde(default)]
    pub token_id: Option<i64>, // to revoke it when sharing is turned off
    #[serde(default)]
    pub folders: Vec<Folder>,
}

#[derive(Serialize, Deserialize, Default, Debug)]
pub struct Config {
    #[serde(default)]
    pub accounts: Vec<Account>,
}

impl Config {
    pub fn load(path: &Path) -> Self {
        fs::read(path)
            .ok()
            .and_then(|b| serde_json::from_slice(&b).ok())
            .unwrap_or_default()
    }

    /// Written aside and renamed: whoever reads it finds the old list or the new one, never half of one.
    pub fn save(&self, path: &Path) -> Result<(), String> {
        if let Some(dir) = path.parent() {
            fs::create_dir_all(dir).map_err(|e| e.to_string())?;
        }
        let tmp = path.with_extension(format!("json.{}.tmp", std::process::id()));
        fs::write(&tmp, serde_json::to_vec_pretty(self).unwrap()).map_err(|e| e.to_string())?;
        fs::rename(&tmp, path).map_err(|e| e.to_string())
    }

    fn account(&self, server: &str) -> Option<&Account> {
        self.accounts.iter().find(|a| a.server == server)
    }

    fn account_mut(&mut self, server: &str) -> Option<&mut Account> {
        self.accounts.iter_mut().find(|a| a.server == server)
    }
}

// ---------- the CLI's folders on this computer ----------
// `org files run` (or the bots' agent service) may serve folders of this computer too. Both can run: each folder is
// served by the connection that came last, and the other one idles. The app shows the CLI's folders of the same
// server and can take them over (take_cli): they leave the CLI's list, which `org files run` reads again every 4 s.

fn cli_file() -> Option<PathBuf> {
    let base = match std::env::var_os("XDG_CONFIG_HOME").filter(|v| !v.is_empty()) {
        Some(x) => PathBuf::from(x),
        #[allow(deprecated)]
        None => std::env::home_dir()?.join(".config"),
    };
    Some(base.join("organizer").join("folders.json"))
}

/// The CLI's folders.json: {folders: [{id, name, path, write, mounted, server, workspace}]}, server without the
/// final "/".
#[derive(Serialize, Deserialize, Clone, Debug)]
struct CliFolder {
    server: String,
    #[serde(flatten)]
    folder: Folder,
}

fn cli_folders(file: &Path) -> Vec<Value> {
    fs::read(file)
        .ok()
        .and_then(|b| serde_json::from_slice::<Value>(&b).ok())
        .and_then(|v| v.get("folders").and_then(Value::as_array).cloned())
        .unwrap_or_default()
}

fn same_server(cli: &str, base: &str) -> bool {
    cli.trim_end_matches('/') == base.trim_end_matches('/')
}

// ---------- what the card in Settings shows ----------

#[derive(Serialize, Clone, Debug)]
pub struct LogLine {
    pub at: u64, // ms since 1970: the page writes it in the person's time
    pub text: String,
}

#[derive(Serialize, Clone, Debug)]
pub struct StreamError {
    pub status: u16, // 0: no answer (offline, the server is down); 401: the token no longer works
    pub message: String,
}

#[derive(Serialize, Debug)]
pub struct FolderStatus {
    pub id: i64,
    pub name: String,
    pub place: String, // the last part of its path only: the path never leaves this computer, not even to the page
    pub write: bool,
    pub workspace: i64,
    pub online: bool,
    pub problem: Option<&'static str>, // the last refusal: denied, unmounted, full…
}

#[derive(Serialize, Debug)]
pub struct Status {
    pub enabled: bool,
    pub host: String,
    pub user: String,
    pub connected: bool, // the computer's own stream: "Connect a folder" can reach it
    pub error: Option<StreamError>,
    pub folders: Vec<FolderStatus>,
    pub cli: Vec<String>,       // folders that `org files run` has here for the same server
    pub elsewhere: Vec<String>, // other servers this computer shares folders with
    pub log: Vec<LogLine>,
}

// ---------- the running state ----------

/// What the folder dialog says: the workspace and whose folder it is.
pub struct PickPrompt {
    pub workspace: String,
    pub user: String,
    pub write: bool,
}

/// The window to choose a folder (blocking; called off the async threads): the chosen folder, or None.
pub type Picker = Arc<dyn Fn(&PickPrompt) -> Option<PathBuf> + Send + Sync>;

#[derive(Clone)]
struct PickJob {
    id: String,
    workspace: i64,
    write: bool,
}

struct Stream {
    ids: Vec<i64>, // the folders it was opened with: a new one needs a new connection
    stop: CancellationToken,
    generation: u64,
    online: bool,
    served: HashSet<i64>, // what the server said it serves (hello)
}

/// An account being served: its token and its connections.
struct Live {
    token: String,
    stop: CancellationToken,       // the parent of all its connections
    streams: HashMap<i64, Stream>, // workspace → its stream
    connected: bool,
    error: Option<StreamError>,
    problems: HashMap<i64, &'static str>, // folder → the last refusal
    picking: Option<PickJob>,             // the latest "pick": a new one replaces it, "unpick" drops it
    dialog: bool,                         // the folder dialog is open
}

struct Inner {
    config: Config,
    live: HashMap<String, Live>,
    log: VecDeque<LogLine>,
    generation: u64,
}

/// The connected folders of this computer, for every server it shares them with.
pub struct Sharing {
    rt: Handle,
    file: PathBuf,
    cli: Option<PathBuf>,
    host: String,
    lang: String,
    picker: Option<Picker>,
    http: reqwest::Client,
    inner: Mutex<Inner>,
}

/// The server's API with the token: base is the address of the UI (".../"), the API is under api/.
#[derive(Clone)]
struct Api {
    http: reqwest::Client,
    base: Url,
    token: String,
    lang: String,
}

#[derive(Debug)]
struct ApiError {
    status: u16,
    message: String,
}

impl Api {
    fn req(&self, method: Method, path: &str, ws: Option<i64>) -> RequestBuilder {
        let url = self
            .base
            .join(&format!("api/{path}"))
            .unwrap_or_else(|_| self.base.clone());
        let r = self
            .http
            .request(method, url)
            .bearer_auth(&self.token)
            .header("X-Requested-With", "organizer")
            .header("X-Lang", &self.lang);
        match ws {
            Some(ws) => r.header("X-Workspace", ws.to_string()),
            None => r,
        }
    }

    async fn call(&self, method: Method, path: &str, ws: Option<i64>, body: Option<Value>) -> Result<Value, ApiError> {
        let mut r = self.req(method, path, ws);
        if let Some(b) = body {
            r = r.header(header::CONTENT_TYPE, "application/json").body(b.to_string());
        }
        let res = match timeout(CALL_TIME, r.send()).await {
            Ok(Ok(res)) => res,
            Ok(Err(e)) => {
                return Err(ApiError {
                    status: 0,
                    message: e.to_string(),
                })
            }
            Err(_) => {
                return Err(ApiError {
                    status: 0,
                    message: "The server does not answer".into(),
                })
            }
        };
        if !res.status().is_success() {
            return Err(error_of(res).await);
        }
        let text = res.text().await.map_err(|e| ApiError {
            status: 0,
            message: e.to_string(),
        })?;
        Ok(serde_json::from_str(&text).unwrap_or(Value::Null))
    }
}

/// The server's error ({error: "…"} in the person's language), or the status.
async fn error_of(res: Response) -> ApiError {
    let status = res.status();
    let message = res
        .text()
        .await
        .ok()
        .and_then(|t| serde_json::from_str::<Value>(&t).ok())
        .and_then(|v| v.get("error").and_then(Value::as_str).map(String::from))
        .unwrap_or_else(|| status.to_string());
    ApiError {
        status: status.as_u16(),
        message,
    }
}

fn now_ms() -> u64 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_millis() as u64)
        .unwrap_or(0)
}

enum Conn {
    Up,
    Down(Option<String>),
    Refused(u16, String),
}

/// Keeps a stream of events open until stop: on_event(type, data) for each one, false ends it. path() is asked at
/// each connection (the folders may have changed); None ends it. optional: a server without that stream (404, an
/// older one) is left alone.
#[allow(clippy::too_many_arguments)]
async fn listen(
    api: &Api,
    path: impl Fn() -> Option<String>,
    ws: Option<i64>,
    stop: &CancellationToken,
    optional: bool,
    mut on_state: impl FnMut(Conn),
    mut on_event: impl FnMut(&str, Value) -> bool,
) {
    let mut wait = FIRST_WAIT;
    while !stop.is_cancelled() {
        let Some(p) = path() else { return };
        let send = api
            .req(Method::GET, &p, ws)
            .header(header::ACCEPT, "text/event-stream")
            .send();
        let res = tokio::select! {
            r = timeout(SILENCE, send) => r,
            _ = stop.cancelled() => return,
        };
        match res {
            Ok(Ok(r)) if r.status().is_success() => {
                wait = FIRST_WAIT;
                on_state(Conn::Up);
                if !read_events(r, stop, &mut on_event).await {
                    return;
                }
                on_state(Conn::Down(None));
            }
            Ok(Ok(r)) => {
                let e = error_of(r).await;
                if optional && e.status == 404 {
                    return;
                }
                on_state(Conn::Refused(e.status, e.message));
                wait = REFUSED_WAIT; // refused: not in a hurry to ask again
            }
            Ok(Err(e)) => on_state(Conn::Down(Some(e.to_string()))),
            Err(_) => on_state(Conn::Down(Some("The server does not answer".into()))),
        }
        tokio::select! {
            _ = tokio::time::sleep(wait) => {}
            _ = stop.cancelled() => return,
        }
        wait = (wait * 2).min(MAX_WAIT);
    }
}

/// The events of one connection: true when it is lost (to open it again), false when it is over (stop, or on_event
/// said so).
async fn read_events(
    mut r: Response,
    stop: &CancellationToken,
    on_event: &mut impl FnMut(&str, Value) -> bool,
) -> bool {
    let mut buf: Vec<u8> = vec![];
    loop {
        let chunk = tokio::select! {
            c = timeout(SILENCE, r.chunk()) => c,
            _ = stop.cancelled() => return false,
        };
        let Ok(Ok(Some(bytes))) = chunk else { return true }; // silence, error or the end
        buf.extend_from_slice(&bytes);
        while let Some(i) = buf.windows(2).position(|w| w == b"\n\n") {
            let ev: Vec<u8> = buf.drain(..i + 2).collect();
            let text = String::from_utf8_lossy(&ev);
            let (mut kind, mut data) = (None, None);
            for line in text.lines() {
                if let Some(x) = line.strip_prefix("event: ") {
                    kind = Some(x);
                } else if let Some(x) = line.strip_prefix("data: ") {
                    data = Some(x);
                }
            }
            // ": ping" comments have neither: they only keep the connection alive.
            if let (Some(k), Some(Ok(v))) = (kind, data.map(serde_json::from_str::<Value>)) {
                if !on_event(k, v) {
                    return false;
                }
            }
        }
    }
}

fn enc(s: &str) -> String {
    url::form_urlencoded::byte_serialize(s.as_bytes()).collect()
}

impl Sharing {
    /// rt: where the connections run; file: the list of the folders (folders.json); picker: the folder dialog (None:
    /// this computer cannot open one, "Connect a folder" says to use the command).
    pub fn new(rt: Handle, file: PathBuf, host: String, lang: &str, picker: Option<Picker>) -> Arc<Self> {
        // The app's version in X-Organizer-App, as in all of the app's own requests (docs/design/UPDATES.md).
        let mut headers = header::HeaderMap::new();
        headers.insert(
            crate::device::APP_HEADER,
            header::HeaderValue::from_static(crate::VERSION),
        );
        let http = reqwest::Client::builder()
            .user_agent(concat!("organizer-app/", env!("CARGO_PKG_VERSION")))
            .default_headers(headers)
            .connect_timeout(Duration::from_secs(15))
            .build()
            .expect("the HTTP client");
        Arc::new(Sharing {
            rt,
            inner: Mutex::new(Inner {
                config: Config::load(&file),
                live: HashMap::new(),
                log: VecDeque::new(),
                generation: 0,
            }),
            file,
            cli: cli_file(),
            host,
            lang: lang.to_string(),
            picker,
            http,
        })
    }

    /// Another place for the CLI's folders.json (the tests; the default is the CLI's own).
    pub fn with_cli_file(self: Arc<Self>, file: PathBuf) -> Arc<Self> {
        let mut s = Arc::try_unwrap(self).ok().expect("not shared yet");
        s.cli = Some(file);
        Arc::new(s)
    }

    fn log(&self, text: impl Into<String>) {
        let text = text.into();
        eprintln!("[folders] {text}");
        let mut inner = self.inner.lock().unwrap();
        inner.log.push_back(LogLine { at: now_ms(), text });
        while inner.log.len() > LOG_LINES {
            inner.log.pop_front();
        }
    }

    fn save(&self, inner: &Inner) {
        if let Err(e) = inner.config.save(&self.file) {
            eprintln!("[folders] cannot write {}: {e}", self.file.display());
        }
    }

    fn api(&self, server: &str) -> Option<Api> {
        let inner = self.inner.lock().unwrap();
        let live = inner.live.get(server)?;
        Some(Api {
            http: self.http.clone(),
            base: Url::parse(server).ok()?,
            token: live.token.clone(),
            lang: self.lang.clone(),
        })
    }

    /// The servers whose folders are served when the app starts (their tokens are in the keychain).
    pub fn enabled_servers(&self) -> Vec<String> {
        let inner = self.inner.lock().unwrap();
        inner
            .config
            .accounts
            .iter()
            .filter(|a| a.enabled)
            .map(|a| a.server.clone())
            .collect()
    }

    /// Sharing turned on: remembered, and started with this token.
    pub fn enable(
        self: &Arc<Self>,
        server: &str,
        user: &str,
        token: String,
        token_id: Option<i64>,
    ) -> Result<(), String> {
        {
            let mut inner = self.inner.lock().unwrap();
            if inner.config.account(server).is_none() {
                inner.config.accounts.push(Account {
                    server: server.to_string(),
                    ..Default::default()
                });
            }
            let a = inner.config.account_mut(server).unwrap();
            a.enabled = true;
            a.user = user.to_string();
            a.token_id = token_id;
            inner.config.save(&self.file)?;
        }
        self.start(server, token);
        Ok(())
    }

    /// Sharing turned off: the connections close, the folders stay in the list (on the server they are only offline),
    /// for when it is turned on again. The id of the token to revoke.
    pub fn disable(&self, server: &str) -> Result<Option<i64>, String> {
        let mut inner = self.inner.lock().unwrap();
        if let Some(live) = inner.live.remove(server) {
            live.stop.cancel();
        }
        let Some(a) = inner.config.account_mut(server) else {
            return Ok(None);
        };
        a.enabled = false;
        let id = a.token_id.take();
        inner.config.save(&self.file)?;
        Ok(id)
    }

    /// Serves the account's folders (and this computer's stream) with this token, from now until disable.
    pub fn start(self: &Arc<Self>, server: &str, token: String) {
        {
            let mut inner = self.inner.lock().unwrap();
            if let Some(old) = inner.live.remove(server) {
                old.stop.cancel();
            }
            let stop = CancellationToken::new();
            inner.live.insert(
                server.to_string(),
                Live {
                    token,
                    stop: stop.clone(),
                    streams: HashMap::new(),
                    connected: false,
                    error: None,
                    problems: HashMap::new(),
                    picking: None,
                    dialog: false,
                },
            );
            let (me, server) = (self.clone(), server.to_string());
            self.rt.spawn(async move { me.computer(server, stop).await });
        }
        self.sync_streams(server);
    }

    /// The token could not be read (keychain refused, entry gone): shown in the card.
    pub fn set_error(&self, server: &str, message: String) {
        self.log(format!("{server}: {message}"));
        let mut inner = self.inner.lock().unwrap();
        inner.live.insert(
            server.to_string(),
            Live {
                token: String::new(),
                stop: CancellationToken::new(),
                streams: HashMap::new(),
                connected: false,
                error: Some(StreamError { status: 401, message }),
                problems: HashMap::new(),
                picking: None,
                dialog: false,
            },
        );
    }

    pub fn stop_all(&self) {
        let mut inner = self.inner.lock().unwrap();
        for (_, live) in inner.live.drain() {
            live.stop.cancel();
        }
    }

    /// One stream per workspace with folders: opened for a workspace that has none yet, opened again when a folder
    /// was added (a connection serves the folders it was opened with), closed for a workspace left without folders.
    fn sync_streams(self: &Arc<Self>, server: &str) {
        let mut inner = self.inner.lock().unwrap();
        let mut groups: BTreeMap<i64, Vec<i64>> = BTreeMap::new();
        for f in inner
            .config
            .account(server)
            .map(|a| a.folders.as_slice())
            .unwrap_or_default()
        {
            groups.entry(f.workspace).or_default().push(f.id);
        }
        inner.generation += 1;
        let generation = inner.generation;
        let Some(live) = inner.live.get_mut(server) else { return };
        if live.token.is_empty() {
            return;
        }
        live.streams.retain(|ws, s| {
            let keep = groups.contains_key(ws);
            if !keep {
                s.stop.cancel();
            }
            keep
        });
        for (ws, ids) in groups {
            if live
                .streams
                .get(&ws)
                .is_some_and(|s| ids.iter().all(|i| s.ids.contains(i)))
            {
                continue;
            }
            if let Some(old) = live.streams.remove(&ws) {
                old.stop.cancel();
            }
            let stop = live.stop.child_token();
            live.streams.insert(
                ws,
                Stream {
                    ids,
                    stop: stop.clone(),
                    generation,
                    online: false,
                    served: HashSet::new(),
                },
            );
            let (me, server) = (self.clone(), server.to_string());
            self.rt
                .spawn(async move { me.serve(server, ws, generation, stop).await });
        }
    }

    /// The stream of one workspace's folders.
    async fn serve(self: Arc<Self>, server: String, ws: i64, generation: u64, stop: CancellationToken) {
        let Some(api) = self.api(&server) else { return };
        // Whether the folders are there at all (a file server not mounted, macOS refusing to read it): said in the
        // card before anyone asks, and on macOS the system asks for the permission now, while the app is in use.
        let folders: Vec<Folder> = {
            let inner = self.inner.lock().unwrap();
            let a = inner.config.account(&server);
            a.map(|a| a.folders.iter().filter(|f| f.workspace == ws).cloned().collect())
                .unwrap_or_default()
        };
        for f in folders {
            let me = self.clone();
            let server = server.clone();
            self.rt.spawn_blocking(move || {
                let r = foldershare::locate(&f, "").and_then(|(_, real)| Ok(fs::read_dir(real).map(|_| ())?));
                me.note(&server, f.id, r.err().map(|p| p.code));
            });
        }
        let path = || {
            let inner = self.inner.lock().unwrap();
            let ids: Vec<String> = inner
                .config
                .account(&server)?
                .folders
                .iter()
                .filter(|f| f.workspace == ws)
                .map(|f| f.id.to_string())
                .collect();
            (!ids.is_empty()).then(|| format!("folders/link?ids={}", ids.join(",")))
        };
        let names = || {
            let inner = self.inner.lock().unwrap();
            let a = inner.config.account(&server);
            a.map(|a| {
                a.folders
                    .iter()
                    .filter(|f| f.workspace == ws)
                    .map(|f| f.name.clone())
                    .collect::<Vec<_>>()
                    .join(", ")
            })
            .unwrap_or_default()
        };
        let on_state = |c: Conn| {
            let text = match &c {
                Conn::Up => format!("{} connected", names()),
                Conn::Down(why) => format!(
                    "{}: connection lost, trying again{}",
                    names(),
                    why.as_ref().map(|w| format!(" ({w})")).unwrap_or_default()
                ),
                Conn::Refused(status, msg) => format!("{}: refused ({status}): {msg}", names()),
            };
            self.log(text);
            let mut inner = self.inner.lock().unwrap();
            let Some(live) = inner.live.get_mut(&server) else {
                return;
            };
            let up = matches!(c, Conn::Up);
            match c {
                Conn::Up => live.error = None,
                Conn::Refused(status, message) => live.error = Some(StreamError { status, message }),
                Conn::Down(_) => {}
            }
            if let Some(s) = live.streams.get_mut(&ws).filter(|s| s.generation == generation) {
                s.online = up;
            }
        };
        let on_event = |kind: &str, data: Value| -> bool {
            match kind {
                "hello" => {
                    let ids: HashSet<i64> = data["ids"]
                        .as_array()
                        .map(|a| a.iter().filter_map(Value::as_i64).collect())
                        .unwrap_or_default();
                    let mut inner = self.inner.lock().unwrap();
                    if let Some(s) = inner
                        .live
                        .get_mut(&server)
                        .and_then(|l| l.streams.get_mut(&ws))
                        .filter(|s| s.generation == generation)
                    {
                        s.served = ids;
                    }
                    true
                }
                "job" => {
                    self.on_job(&server, ws, data);
                    true
                }
                // Disconnected from the app: forgotten here; with no folder left the stream closes.
                "gone" => {
                    let id = data["folder"].as_i64().unwrap_or(0);
                    let mut inner = self.inner.lock().unwrap();
                    let mut name = None;
                    if let Some(a) = inner.config.account_mut(&server) {
                        if let Some(i) = a.folders.iter().position(|f| f.id == id && f.workspace == ws) {
                            name = Some(a.folders.remove(i).name);
                        }
                    }
                    let left = inner
                        .config
                        .account(&server)
                        .is_some_and(|a| a.folders.iter().any(|f| f.workspace == ws));
                    self.save(&inner);
                    drop(inner);
                    if let Some(n) = name {
                        self.log(format!("{n} disconnected from the app"));
                    }
                    left
                }
                _ => true,
            }
        };
        listen(&api, path, Some(ws), &stop, false, on_state, on_event).await;
        let mut inner = self.inner.lock().unwrap();
        if let Some(live) = inner.live.get_mut(&server) {
            if live.streams.get(&ws).is_some_and(|s| s.generation == generation) {
                live.streams.remove(&ws);
            }
        }
    }

    /// The last refusal of a folder (None: it works), for the card.
    fn note(&self, server: &str, folder: i64, code: Option<&'static str>) {
        let mut inner = self.inner.lock().unwrap();
        if let Some(live) = inner.live.get_mut(server) {
            match code {
                Some(c @ ("denied" | "unmounted" | "full" | "readonly")) => {
                    live.problems.insert(folder, c);
                }
                _ => {
                    live.problems.remove(&folder);
                }
            }
        }
    }

    fn folder(&self, server: &str, ws: i64, id: i64) -> Option<Folder> {
        let inner = self.inner.lock().unwrap();
        inner
            .config
            .account(server)?
            .folders
            .iter()
            .find(|f| f.id == id && f.workspace == ws)
            .cloned()
    }

    /// A request: answered off the stream (a slow file server never holds the others up).
    fn on_job(self: &Arc<Self>, server: &str, ws: i64, job: Value) {
        let Some(api) = self.api(server) else { return };
        let Some(id) = job["id"].as_str().map(String::from) else {
            return;
        };
        let folder = job["folder"].as_i64().and_then(|f| self.folder(server, ws, f));
        let stop = {
            let inner = self.inner.lock().unwrap();
            inner.live.get(server).map(|l| l.stop.clone()).unwrap_or_default()
        };
        let (me, server) = (self.clone(), server.to_string());
        self.rt.spawn(async move {
            let op = job["op"].as_str().unwrap_or("").to_string();
            let out = match &folder {
                None => Err(problem("missing")),
                Some(f) if op == "write" => write(&api, ws, &id, f, &job, &stop).await,
                Some(f) => {
                    let (f, job) = (f.clone(), job.clone());
                    tokio::task::spawn_blocking(move || foldershare::answer(&f, &job))
                        .await
                        .unwrap_or_else(|_| Err(problem("failed")))
                }
            };
            let name = folder
                .as_ref()
                .map(|f| f.name.clone())
                .unwrap_or_else(|| job["folder"].to_string());
            match &out {
                Ok(Answer::Json(v)) if op == "write" || op == "mkdir" => {
                    me.log(format!("+ {name}/{}", v["path"].as_str().unwrap_or("")));
                }
                Err(p) if p.code == "failed" || p.code == "denied" => {
                    me.log(format!(
                        "{name}: {op}: {}",
                        if p.detail.is_empty() { p.code } else { &p.detail }
                    ));
                }
                _ => {}
            }
            if let Some(f) = &folder {
                // A missing file or a changed one says nothing about the folder; the others are its state.
                match &out {
                    Err(p) if matches!(p.code, "missing" | "changed" | "notdir" | "notfile" | "failed") => {}
                    Err(p) => me.note(&server, f.id, Some(p.code)),
                    Ok(_) => me.note(&server, f.id, None),
                }
            }
            reply(&api, ws, &id, out, &me, &server).await;
        });
    }

    // ---------- this computer's stream: "Connect a folder" ----------

    async fn computer(self: Arc<Self>, server: String, stop: CancellationToken) {
        let Some(api) = self.api(&server) else { return };
        let path = format!(
            "folders/computer?host={}{}",
            enc(&self.host),
            if self.picker.is_some() { "&pick=1" } else { "" }
        );
        let on_state = |c: Conn| {
            let mut inner = self.inner.lock().unwrap();
            let Some(live) = inner.live.get_mut(&server) else {
                return;
            };
            live.connected = matches!(c, Conn::Up);
            match c {
                Conn::Up => live.error = None,
                Conn::Refused(status, message) => live.error = Some(StreamError { status, message }),
                Conn::Down(Some(message)) => live.error = Some(StreamError { status: 0, message }),
                Conn::Down(None) => {}
            }
        };
        let on_event = |kind: &str, data: Value| -> bool {
            let id = data["id"].as_str().unwrap_or("").to_string();
            match kind {
                "pick" => self.on_pick(
                    &server,
                    PickJob {
                        id,
                        workspace: data["workspace"].as_i64().unwrap_or(0),
                        write: data["write"].as_bool().unwrap_or(false),
                    },
                ),
                "unpick" => {
                    let mut inner = self.inner.lock().unwrap();
                    if let Some(live) = inner.live.get_mut(&server) {
                        if live.picking.as_ref().is_some_and(|p| p.id == id) {
                            live.picking = None;
                        }
                    }
                }
                _ => {}
            }
            true
        };
        listen(&api, || Some(path.clone()), None, &stop, true, on_state, on_event).await;
    }

    /// One window at a time: a new request while it is open replaces the one it was opened for (the system's dialog
    /// cannot be closed from here: "unpick" only makes its answer go nowhere).
    fn on_pick(self: &Arc<Self>, server: &str, job: PickJob) {
        if self.picker.is_none() {
            return;
        }
        let mut inner = self.inner.lock().unwrap();
        let Some(live) = inner.live.get_mut(server) else { return };
        live.picking = Some(job);
        if !live.dialog {
            live.dialog = true;
            let (me, server) = (self.clone(), server.to_string());
            self.rt.spawn(async move { me.picks(server).await });
        }
    }

    async fn picks(self: Arc<Self>, server: String) {
        loop {
            let first = {
                let mut inner = self.inner.lock().unwrap();
                let Some(live) = inner.live.get_mut(&server) else {
                    return;
                };
                match live.picking.clone() {
                    Some(p) => p,
                    None => {
                        live.dialog = false;
                        return;
                    }
                }
            };
            let Some(api) = self.api(&server) else { return };
            let chosen = match api.call(Method::GET, "me", Some(first.workspace), None).await {
                Ok(me) => {
                    let ws = me["workspaces"]
                        .as_array()
                        .and_then(|l| l.iter().find(|w| w["id"].as_i64() == Some(first.workspace)))
                        .and_then(|w| w["name"].as_str())
                        .unwrap_or("?")
                        .to_string();
                    let prompt = PickPrompt {
                        workspace: ws,
                        user: me["user"]["username"].as_str().unwrap_or("").to_string(),
                        write: first.write,
                    };
                    let picker = self.picker.clone().unwrap();
                    Ok(tokio::task::spawn_blocking(move || picker(&prompt))
                        .await
                        .ok()
                        .flatten())
                }
                Err(e) => Err(e.message),
            };
            // The one asked for now: the latest (it replaced the first while the window was open), or none (the
            // person gave up in the app, or 5 minutes passed): then the choice goes nowhere.
            let job = {
                let mut inner = self.inner.lock().unwrap();
                let Some(live) = inner.live.get_mut(&server) else {
                    return;
                };
                live.picking.take()
            };
            let Some(job) = job else { continue };
            let answer = match chosen {
                Err(e) => {
                    self.log(format!("Connect a folder: {e}"));
                    json!({ "problem": "failed" })
                }
                Ok(None) => json!({ "problem": "cancelled" }),
                Ok(Some(dir)) => match self.choose(&api, &server, &job, dir).await {
                    Ok(v) => v,
                    Err((word, why)) => {
                        if !why.is_empty() {
                            self.log(format!("Connect a folder: {why}"));
                        }
                        json!({ "problem": word })
                    }
                },
            };
            if let Err(e) = api
                .call(Method::POST, &format!("folders/pick/{}", job.id), None, Some(answer))
                .await
            {
                if e.status != 404 {
                    self.log(format!("Connect a folder: {}", e.message)); // 404: too late
                }
            }
        }
    }

    /// The folder chosen in the window: registered in the workspace with its own name ("name (2)" when the person
    /// has one so called already; the same folder connected again keeps its name).
    async fn choose(
        self: &Arc<Self>,
        api: &Api,
        server: &str,
        job: &PickJob,
        dir: PathBuf,
    ) -> Result<Value, (&'static str, String)> {
        let failed = |e: String| ("failed", e);
        let real = fs::canonicalize(&dir).map_err(|e| failed(e.to_string()))?;
        if foldershare::too_much(&real) {
            return Err(("whole", String::new()));
        }
        let ws = Some(job.workspace);
        let me = api
            .call(Method::GET, "me", ws, None)
            .await
            .map_err(|e| failed(e.message))?;
        let uid = me["user"]["id"].as_i64();
        let here = {
            let inner = self.inner.lock().unwrap();
            inner
                .config
                .account(server)
                .and_then(|a| {
                    a.folders
                        .iter()
                        .find(|f| f.workspace == job.workspace && f.path == real)
                })
                .map(|f| f.name.clone())
        };
        let name = match here {
            Some(n) => n,
            None => {
                let list = api
                    .call(Method::GET, "folders", ws, None)
                    .await
                    .map_err(|e| failed(e.message))?;
                let taken: HashSet<String> = list
                    .as_array()
                    .map(|l| {
                        l.iter()
                            .filter(|f| f["created_by"].as_i64() == uid)
                            .filter_map(|f| f["name"].as_str().map(str::to_lowercase))
                            .collect()
                    })
                    .unwrap_or_default();
                let base = real
                    .file_name()
                    .map(|n| n.to_string_lossy().into_owned())
                    .unwrap_or_else(|| "Folder".into());
                (1..)
                    .map(|n| if n == 1 { base.clone() } else { format!("{base} ({n})") })
                    .find(|x| !taken.contains(&x.to_lowercase()))
                    .unwrap()
            }
        };
        let r = api
            .call(
                Method::POST,
                "folders",
                ws,
                Some(json!({ "name": name, "host": self.host, "write": job.write })),
            )
            .await
            .map_err(|e| failed(e.message))?;
        let (Some(id), Some(name)) = (r["id"].as_i64(), r["name"].as_str()) else {
            return Err(failed("no id from the server".into()));
        };
        let mounted = {
            let r = real.clone();
            tokio::task::spawn_blocking(move || foldershare::is_mounted(&r))
                .await
                .unwrap_or(false)
        };
        {
            let mut inner = self.inner.lock().unwrap();
            let Some(a) = inner.config.account_mut(server) else {
                return Err(failed("sharing turned off".into()));
            };
            a.folders.retain(|f| !(f.id == id && f.workspace == job.workspace));
            a.folders.push(Folder {
                id,
                name: name.to_string(),
                path: real,
                write: job.write,
                mounted,
                workspace: job.workspace,
            });
            self.save(&inner);
        }
        self.log(format!("+ {name}"));
        self.sync_streams(server);
        Ok(json!({ "folder": id, "name": name }))
    }

    // ---------- from the card ----------

    /// Disconnects a folder from the app (only its owner can): nobody sees it any more, its files stay where they
    /// are. One the server no longer has (404) is only forgotten here.
    pub async fn disconnect(self: &Arc<Self>, server: &str, id: i64) -> Result<(), String> {
        let ws = {
            let inner = self.inner.lock().unwrap();
            let a = inner.config.account(server).ok_or("Not shared")?;
            a.folders
                .iter()
                .find(|f| f.id == id)
                .map(|f| f.workspace)
                .ok_or("Folder not found")?
        };
        if let Some(api) = self.api(server) {
            if let Err(e) = api.call(Method::DELETE, &format!("folders/{id}"), Some(ws), None).await {
                if e.status != 404 {
                    return Err(e.message);
                }
            }
        }
        {
            let mut inner = self.inner.lock().unwrap();
            if let Some(a) = inner.config.account_mut(server) {
                a.folders.retain(|f| !(f.id == id && f.workspace == ws));
            }
            self.save(&inner);
        }
        self.sync_streams(server);
        Ok(())
    }

    /// The folders `org files run` serves for this server move here: out of the CLI's folders.json (it reads it again
    /// every 4 s and stops serving them), into the app's list, with the same ids (they stay the same folders, with
    /// their links and shares). How many moved.
    pub fn take_cli(self: &Arc<Self>, server: &str) -> Result<usize, String> {
        let file = self.cli.clone().ok_or("No CLI settings here")?;
        let all = cli_folders(&file);
        let (mine, rest): (Vec<Value>, Vec<Value>) = all
            .into_iter()
            .partition(|f| f["server"].as_str().is_some_and(|s| same_server(s, server)));
        let moved: Vec<Folder> = mine
            .iter()
            .filter_map(|f| serde_json::from_value::<CliFolder>(f.clone()).ok())
            .map(|c| c.folder)
            .collect();
        if moved.is_empty() {
            return Ok(0);
        }
        {
            let mut inner = self.inner.lock().unwrap();
            let a = inner.config.account_mut(server).ok_or("Sharing is off")?;
            for f in &moved {
                a.folders.retain(|x| !(x.id == f.id && x.workspace == f.workspace));
                a.folders.push(f.clone());
            }
            inner.config.save(&self.file)?;
        }
        // The CLI's file as the CLI writes it (atomic, readable only by its owner).
        let text = format!(
            "{}\n",
            serde_json::to_string_pretty(&json!({ "folders": rest })).unwrap()
        );
        let tmp = file.with_extension(format!("json.{}.tmp", std::process::id()));
        fs::write(&tmp, text).map_err(|e| e.to_string())?;
        #[cfg(unix)]
        {
            use std::os::unix::fs::PermissionsExt;
            let _ = fs::set_permissions(&tmp, fs::Permissions::from_mode(0o600));
        }
        fs::rename(&tmp, &file).map_err(|e| e.to_string())?;
        self.log(format!(
            "{} taken over from org files run",
            moved.iter().map(|f| f.name.as_str()).collect::<Vec<_>>().join(", ")
        ));
        self.sync_streams(server);
        Ok(moved.len())
    }

    /// The real place of a folder (to show it in the file manager): only to this computer's own code, never to the
    /// page.
    pub fn path_of(&self, server: &str, id: i64) -> Option<PathBuf> {
        let inner = self.inner.lock().unwrap();
        inner
            .config
            .account(server)?
            .folders
            .iter()
            .find(|f| f.id == id)
            .map(|f| f.path.clone())
    }

    pub fn status(&self, server: &str) -> Status {
        let cli: Vec<Value> = self.cli.as_deref().map(cli_folders).unwrap_or_default();
        let inner = self.inner.lock().unwrap();
        let a = inner.config.account(server);
        let live = inner.live.get(server);
        let folders = a
            .map(|a| {
                a.folders
                    .iter()
                    .map(|f| FolderStatus {
                        id: f.id,
                        name: f.name.clone(),
                        place: f
                            .path
                            .file_name()
                            .map(|n| n.to_string_lossy().into_owned())
                            .unwrap_or_default(),
                        write: f.write,
                        workspace: f.workspace,
                        online: live
                            .and_then(|l| l.streams.get(&f.workspace))
                            .is_some_and(|s| s.online && s.served.contains(&f.id)),
                        problem: live.and_then(|l| l.problems.get(&f.id).copied()),
                    })
                    .collect()
            })
            .unwrap_or_default();
        Status {
            enabled: a.is_some_and(|a| a.enabled),
            host: self.host.clone(),
            user: a.map(|a| a.user.clone()).unwrap_or_default(),
            connected: live.is_some_and(|l| l.connected),
            error: live.and_then(|l| l.error.clone()),
            folders,
            cli: cli
                .iter()
                .filter(|f| f["server"].as_str().is_some_and(|s| same_server(s, server)))
                .filter_map(|f| f["name"].as_str().map(String::from))
                .collect(),
            elsewhere: inner
                .config
                .accounts
                .iter()
                .filter(|x| x.enabled && x.server != server)
                .map(|x| x.server.clone())
                .collect(),
            log: inner.log.iter().cloned().collect(),
        }
    }
}

/// A write: the new file made here first (never over another one), then its bytes from the server. Anything short of
/// the whole file removes it: only the file made here, nobody else's.
async fn write(
    api: &Api,
    ws: i64,
    id: &str,
    f: &Folder,
    job: &Value,
    stop: &CancellationToken,
) -> Result<Answer, Problem> {
    let (f, job2) = (f.clone(), job.clone());
    let (file, disk, rel, size) = tokio::task::spawn_blocking(move || foldershare::prepare_write(&f, &job2))
        .await
        .unwrap_or_else(|_| Err(problem("failed")))?;
    let mut out = tokio::fs::File::from_std(file);
    let work = async {
        let failed = |e: String| Problem {
            code: "failed",
            detail: e,
        };
        let mut res = api
            .req(Method::GET, &format!("folders/jobs/{id}/data"), Some(ws))
            .send()
            .await
            .map_err(|e| failed(e.to_string()))?;
        if !res.status().is_success() {
            return Err(failed(format!("HTTP {} for the data", res.status())));
        }
        let mut got: u64 = 0;
        loop {
            match timeout(SILENCE, res.chunk()).await {
                Ok(Ok(Some(b))) => {
                    got += b.len() as u64;
                    if got > size {
                        return Err(failed(format!("more than {size} bytes")));
                    }
                    out.write_all(&b).await?;
                }
                Ok(Ok(None)) => break,
                Ok(Err(e)) => return Err(failed(e.to_string())),
                Err(_) => return Err(failed("the data stopped coming".into())),
            }
        }
        out.flush().await?;
        if got != size {
            return Err(failed(format!("{got} bytes of {size}")));
        }
        Ok(())
    };
    let done = tokio::select! {
        r = work => r,
        _ = stop.cancelled() => Err(problem("failed")),
    };
    drop(out);
    if let Err(p) = done {
        let _ = tokio::fs::remove_file(&disk).await;
        return Err(p);
    }
    Ok(Answer::Json(json!({ "path": rel })))
}

/// The answer to a request: an object, the bytes of a piece, or the word of what went wrong. 404: the server gave up
/// (time limit, or the person left): dropped. 401: the token was revoked while its stream stayed open (the server
/// checks it only when a stream opens): the card says so.
async fn reply(api: &Api, ws: i64, id: &str, out: Result<Answer, Problem>, sharing: &Sharing, server: &str) {
    let req = api.req(Method::POST, &format!("folders/jobs/{id}"), Some(ws));
    let req = match out {
        Ok(Answer::Bytes(b)) => req.header(header::CONTENT_TYPE, "application/octet-stream").body(b),
        Ok(Answer::Json(v)) => req.header(header::CONTENT_TYPE, "application/json").body(v.to_string()),
        Err(p) => req
            .header(header::CONTENT_TYPE, "application/json")
            .body(json!({ "problem": p.code }).to_string()),
    };
    match timeout(CALL_TIME, req.send()).await {
        Ok(Ok(r)) if r.status().is_success() || r.status().as_u16() == 404 => {}
        Ok(Ok(r)) => {
            let e = error_of(r).await;
            sharing.log(format!("answer refused: {}", e.message));
            if e.status == 401 {
                let mut inner = sharing.inner.lock().unwrap();
                if let Some(live) = inner.live.get_mut(server) {
                    live.error = Some(StreamError {
                        status: 401,
                        message: e.message,
                    });
                }
            }
        }
        Ok(Err(e)) => sharing.log(format!("answer not sent: {e}")),
        Err(_) => sharing.log("answer not sent: the server does not answer"),
    }
}

// ---------- the token in the system's keychain ----------

/// The account is the server's address, so each server has its own token.
pub struct Keychain {
    pub service: String,
}

impl Keychain {
    fn entry(&self, server: &str) -> Result<keyring::Entry, String> {
        keyring::Entry::new(&self.service, server).map_err(|e| e.to_string())
    }

    pub fn set(&self, server: &str, token: &str) -> Result<(), String> {
        self.entry(server)?.set_password(token).map_err(|e| e.to_string())
    }

    pub fn get(&self, server: &str) -> Result<String, String> {
        self.entry(server)?.get_password().map_err(|e| e.to_string())
    }

    pub fn delete(&self, server: &str) -> Result<(), String> {
        match self.entry(server)?.delete_credential() {
            Ok(()) | Err(keyring::Error::NoEntry) => Ok(()),
            Err(e) => Err(e.to_string()),
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn keeps_the_list_whole() {
        let dir = std::env::temp_dir().join(format!("organizer-computer-{}", std::process::id()));
        let _ = fs::remove_dir_all(&dir);
        let file = dir.join("folders.json");
        assert!(Config::load(&file).accounts.is_empty());
        let mut c = Config::default();
        c.accounts.push(Account {
            server: "https://organizer.example.com/".into(),
            user: "anna".into(),
            enabled: true,
            token_id: Some(7),
            folders: vec![Folder {
                id: 3,
                name: "Archive".into(),
                path: "/Volumes/Archive".into(),
                write: false,
                mounted: true,
                workspace: 1,
            }],
        });
        c.save(&file).unwrap();
        let back = Config::load(&file);
        assert_eq!(back.accounts[0].folders, c.accounts[0].folders);
        assert_eq!(back.accounts[0].token_id, Some(7));
        assert!(
            !fs::read_to_string(&file).unwrap().contains("org_"),
            "no token in the file"
        );
        assert_eq!(fs::read_dir(&dir).unwrap().count(), 1, "no temporary file left");
        fs::remove_dir_all(&dir).unwrap();
    }

    #[test]
    fn knows_the_cli_folders_of_the_same_server() {
        assert!(same_server(
            "https://organizer.example.com",
            "https://organizer.example.com/"
        ));
        assert!(same_server(
            "https://example.com/organizer",
            "https://example.com/organizer/"
        ));
        assert!(!same_server("https://example.com", "https://example.com/organizer/"));
        let f: CliFolder = serde_json::from_value(json!({ "id": 2, "name": "Firmware", "path": "/Volumes/Lab/fw",
            "write": true, "mounted": true, "server": "https://organizer.example.com", "workspace": 4 }))
        .unwrap();
        assert_eq!(
            (f.folder.id, f.folder.workspace, f.server.as_str()),
            (2, 4, "https://organizer.example.com")
        );
    }

    #[test]
    fn names_this_computer_like_the_cli() {
        let h = host_name();
        assert!(!h.is_empty() && !h.ends_with(".local"));
    }

    /// The real keychain of this computer (an entry of a test service, removed at the end): only when asked,
    /// `cargo test --lib -- --ignored keychain`, since a locked keychain would ask the person.
    #[test]
    #[ignore]
    fn keeps_the_token_in_the_keychain() {
        let k = Keychain {
            service: "io.github.mitra98t.organizer.test".into(),
        };
        let server = "https://organizer.example.com/";
        k.delete(server).unwrap();
        assert!(k.get(server).is_err());
        k.set(server, "org_not-a-real-token").unwrap();
        assert_eq!(k.get(server).unwrap(), "org_not-a-real-token");
        k.delete(server).unwrap();
        assert!(k.get(server).is_err());
        k.delete(server).unwrap(); // nothing there: fine
    }
}
