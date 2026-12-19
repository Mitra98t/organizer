// The agents' runner (desktop): while the app runs, it starts the owner's agents on this computer when the server
// says a run is due (a scheduled task, Run now, a task marked to start by itself, or something new addressed to the
// agent: a message, a mention, an entry assigned to it… that it then answers by itself), as docs/design/AGENTS.md
// ("Runner") describes. Scheduled tasks belong to whoever uses the client: with the app closed nothing starts, and
// a time that went by meanwhile is recorded by the server as skipped when the runner looks again (never made up).
//
// The loop, per server where it is on: every POLL it asks GET api/agents/runner/work (in each workspace with an
// agent enabled here, naming those agents: only they get work of answering), claims what is due (POST …/claim: two computers never run the same), starts the agent's
// command (agentcmd.rs) in its working folder with the Organizer MCP server configured, sends what the agent does
// as steps (POST …/steps), and ends the run with ok or error (POST …/end) when the command exits, times out, is
// cancelled from the card, or the app quits. One run at a time per agent; different agents run side by side.
//
// Credentials, all in the system's keychain (service "organizer-agent"), never in a file the app keeps:
//   - "<server>#runner": a token of the owner's, made by the page with its session (POST api/tokens, "Organizer
//     app on <host> (agents)"), with which the runner looks for work, claims and reports;
//   - "<server>#<agent id>": the agent's own named token (POST api/agents/:id/tokens, "Organizer app on <host>"),
//     which only the agent's CLI uses, through the MCP server: the runner writes it for each run into a 0600 file of
//     a 0700 folder made for that run, removed at its end (agentcmd.rs says how each CLI reads it).
// The settings (vendor, command, folders, model…) are this computer's: agents.json in the app's config folder,
// never on the server. The page can change them only through the commands in lib.rs; whatever changes what runs
// here (the command, the tools allowed, turning an agent on) is confirmed by the person in a dialog of the app
// itself, so a server's page cannot make this computer run something on its own. Folders are chosen in the system's
// folder dialog.
use crate::agentcmd::{self, Output, Settings, Step};
use reqwest::{header, Method, StatusCode};
use serde::{Deserialize, Serialize};
use serde_json::{json, Value};
use std::{
    collections::{HashMap, VecDeque},
    ffi::OsString,
    fs,
    path::{Path, PathBuf},
    sync::{Arc, Mutex, OnceLock},
    time::{Duration, SystemTime, UNIX_EPOCH},
};
use tokio::{
    io::{AsyncBufReadExt, BufReader},
    runtime::Handle,
    sync::{mpsc, Notify},
    time::timeout,
};
use tokio_util::sync::CancellationToken;
use url::Url;

/// The keychain's service of the runner's tokens.
pub const SERVICE: &str = "organizer-agent";
/// How often the runner asks for work (one cheap GET; Run now in the card asks at once): an agent answers a message
/// within a few seconds.
pub const POLL: Duration = Duration::from_secs(5);
/// A refused token: not in a hurry to ask again.
const REFUSED_WAIT: Duration = Duration::from_secs(60);
const CALL_TIME: Duration = Duration::from_secs(30);
/// A run's longest time, in minutes, unless set otherwise; the server considers a run over after 30 minutes
/// (agents.STUCK), so a longer one could be started again by another computer.
pub const TIMEOUT_MIN: u32 = 20;
pub const TIMEOUT_MAX: u32 = 30;
const LOG_LINES: usize = 40;
const RUNS_KEPT: usize = 30;
const STEPS_KEPT: usize = 50;

// ---------- the keychain ----------

/// Where the tokens are kept: the system's keychain, or memory (the tests).
pub trait Vault: Send + Sync {
    fn get(&self, account: &str) -> Result<Option<String>, String>;
    fn set(&self, account: &str, secret: &str) -> Result<(), String>;
    fn delete(&self, account: &str) -> Result<(), String>;
}

pub struct Keychain {
    pub service: String,
}

impl Keychain {
    fn entry(&self, account: &str) -> Result<keyring::Entry, String> {
        keyring::Entry::new(&self.service, account).map_err(|e| e.to_string())
    }
}

impl Vault for Keychain {
    fn get(&self, account: &str) -> Result<Option<String>, String> {
        match self.entry(account)?.get_password() {
            Ok(s) => Ok(Some(s)),
            Err(keyring::Error::NoEntry) => Ok(None),
            Err(e) => Err(e.to_string()),
        }
    }
    fn set(&self, account: &str, secret: &str) -> Result<(), String> {
        self.entry(account)?.set_password(secret).map_err(|e| e.to_string())
    }
    fn delete(&self, account: &str) -> Result<(), String> {
        match self.entry(account)?.delete_credential() {
            Ok(()) | Err(keyring::Error::NoEntry) => Ok(()),
            Err(e) => Err(e.to_string()),
        }
    }
}

#[derive(Default)]
pub struct Memory(Mutex<HashMap<String, String>>);

impl Vault for Memory {
    fn get(&self, account: &str) -> Result<Option<String>, String> {
        Ok(self.0.lock().unwrap().get(account).cloned())
    }
    fn set(&self, account: &str, secret: &str) -> Result<(), String> {
        self.0.lock().unwrap().insert(account.into(), secret.into());
        Ok(())
    }
    fn delete(&self, account: &str) -> Result<(), String> {
        self.0.lock().unwrap().remove(account);
        Ok(())
    }
}

/// The keychain's account of a token: the server's address (without the final "/") and whose it is: an agent's id,
/// or "runner" for the owner's.
pub fn account(server: &str, who: &str) -> String {
    format!("{}#{who}", server.trim_end_matches('/'))
}

// ---------- what is kept on disk ----------

/// An agent on this computer.
#[derive(Serialize, Deserialize, Clone, Debug, Default, PartialEq)]
#[serde(default)]
pub struct AgentConf {
    pub id: i64,
    pub workspace: i64,
    pub username: String,
    pub name: String,
    pub enabled: bool,
    pub token_id: Option<i64>, // its named token, to revoke it when turned off
    pub timeout_min: u32,
    #[serde(flatten)]
    pub settings: Settings,
}

impl AgentConf {
    fn timeout(&self) -> u32 {
        if self.timeout_min == 0 {
            TIMEOUT_MIN
        } else {
            self.timeout_min.min(TIMEOUT_MAX)
        }
    }
}

#[derive(Serialize, Deserialize, Clone, Debug, Default)]
#[serde(default)]
pub struct Account {
    pub server: String, // the base address, as servers.rs keeps it
    pub user: String,
    pub enabled: bool,
    pub token_id: Option<i64>,
    pub agents: Vec<AgentConf>,
}

#[derive(Serialize, Deserialize, Default, Debug)]
#[serde(default)]
pub struct Config {
    pub accounts: Vec<Account>,
}

impl Config {
    pub fn load(path: &Path) -> Self {
        fs::read(path)
            .ok()
            .and_then(|b| serde_json::from_slice(&b).ok())
            .unwrap_or_default()
    }

    /// Written aside and renamed, like folders.json.
    pub fn save(&self, path: &Path) -> Result<(), String> {
        if let Some(dir) = path.parent() {
            fs::create_dir_all(dir).map_err(|e| e.to_string())?;
        }
        let tmp = path.with_extension(format!("json.{}.tmp", std::process::id()));
        fs::write(&tmp, serde_json::to_vec_pretty(self).unwrap()).map_err(|e| e.to_string())?;
        fs::rename(&tmp, path).map_err(|e| e.to_string())
    }

    fn account_mut(&mut self, server: &str) -> &mut Account {
        if !self.accounts.iter().any(|a| a.server == server) {
            self.accounts.push(Account {
                server: server.into(),
                ..Default::default()
            });
        }
        self.accounts.iter_mut().find(|a| a.server == server).unwrap()
    }

    fn account(&self, server: &str) -> Option<&Account> {
        self.accounts.iter().find(|a| a.server == server)
    }
}

// ---------- what the card shows ----------

#[derive(Serialize, Clone, Debug)]
pub struct LogLine {
    pub at: u64,
    pub text: String,
}

#[derive(Serialize, Clone, Debug)]
pub struct StepAt {
    pub at: u64,
    pub kind: &'static str,
    pub text: String,
}

/// A run of this computer: running, or over (ok, error, or "skipped" never: those are the server's).
#[derive(Serialize, Clone, Debug)]
pub struct RunRecord {
    pub agent: i64,
    pub task_id: i64,
    pub title: String,
    pub run_id: i64,
    pub reason: String,
    pub started: u64,
    pub ended: Option<u64>,
    pub status: String, // running, ok, error
    pub summary: String,
    pub steps: Vec<StepAt>,
}

#[derive(Serialize, Clone, Debug)]
pub struct Problem {
    pub status: u16, // 0: the server cannot be reached; 401: the token no longer works
    pub message: String,
}

#[derive(Serialize, Debug)]
pub struct AgentStatus {
    #[serde(flatten)]
    pub conf: AgentConf,
    pub timeout: u32,
    pub preview: String,
    pub program: String,
    pub installed: Option<String>, // where the program is (the login shell's PATH), or null
    pub has_token: bool,
    pub problem: Option<String>, // its token no longer works…
    pub running: Option<RunRecord>,
}

#[derive(Serialize, Debug)]
pub struct Status {
    pub enabled: bool,
    pub host: String,
    pub user: String,
    pub looked: Option<u64>, // the last time it asked the server for work
    pub error: Option<Problem>,
    pub agents: Vec<AgentStatus>,
    pub runs: Vec<RunRecord>, // newest first
    pub log: Vec<LogLine>,
    pub elsewhere: Vec<String>, // other servers it runs agents for
}

// ---------- the running state ----------

struct Running {
    record: RunRecord,
    cancel: CancellationToken,
    why: Arc<Mutex<Option<String>>>, // why it was cancelled
}

struct Live {
    token: String,
    stop: CancellationToken,
    wake: Arc<Notify>,
    error: Option<Problem>,
    looked: Option<u64>,
    tokens: HashMap<i64, String>,   // agent → its token (read from the keychain)
    problems: HashMap<i64, String>, // agent → what is wrong with it here
    running: HashMap<i64, Running>, // agent → its run in progress
    runs: VecDeque<RunRecord>,      // the last ones that ended
}

struct Inner {
    config: Config,
    live: HashMap<String, Live>,
    log: VecDeque<LogLine>,
}

/// The tokens to revoke when the runner is turned off: the owner's, and (agent, token) of each agent.
pub type Revoke = (Option<i64>, Vec<(i64, i64)>);

/// What the person confirms in a dialog of the app (the text says what will run): false = refused.
pub type Confirm = Arc<dyn Fn(&str) -> bool + Send + Sync>;

pub struct Runner {
    rt: Handle,
    file: PathBuf,
    host: String,
    lang: String,
    vault: Arc<dyn Vault>,
    confirm: Option<Confirm>,
    http: reqwest::Client,
    path: OnceLock<OsString>,
    poll: Duration,
    minute: Duration,
    inner: Mutex<Inner>,
}

fn now_ms() -> u64 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_millis() as u64)
        .unwrap_or(0)
}

/// A due run, as GET api/agents/runner/work gives it. reason "messages": no task (task_id 0), what is new for the
/// agent between the inbox cursors since and until (the claim gives them again, as they are then), pending items.
#[derive(Deserialize, Clone, Debug, Default)]
#[serde(default)]
pub struct Work {
    pub task_id: i64,
    pub agent_id: i64,
    pub agent: String,
    pub vendor: String,
    pub title: String,
    pub description: String,
    pub reason: String,
    pub repeats: bool,
    pub since: String,
    pub until: String,
    pub pending: i64,
}

impl Work {
    /// A run of answering what is new for the agent, not of a task.
    pub fn answering(&self) -> bool {
        self.reason == "messages"
    }

    /// What it is, for the activity: the task, or answering.
    fn what(&self) -> String {
        if self.answering() {
            "answering messages".into()
        } else {
            format!("task #{}", self.task_id)
        }
    }
}

/// The prompt of a run: the task, why it runs now, and how to report through the Organizer tools; or, answering,
/// how to read what is new and answer each thing.
pub fn prompt(w: &Work, run_id: i64, conf: &AgentConf, host: &str) -> String {
    if w.answering() {
        return answer_prompt(w, run_id, conf, host);
    }
    let why = match w.reason.as_str() {
        "schedule" => "its scheduled time has come",
        "catch_up" => "its scheduled time went by while this computer was off, and it is made up now",
        "run_now" => "your owner asked for it now (Run now)",
        "auto" => "it is marked to start by itself",
        _ => "your owner started it",
    };
    let mut p = format!(
        "You are the Organizer agent \"{name}\" (+{user}), started by your owner's Organizer app on the computer \
         \"{host}\" to work on a task of their board.\n\n\
         Task #{task}: {title}\n",
        name = if conf.name.is_empty() {
            &conf.username
        } else {
            &conf.name
        },
        user = conf.username,
        task = w.task_id,
        title = w.title,
    );
    if !w.description.trim().is_empty() {
        p.push_str(&format!("\n{}\n", w.description.trim()));
    }
    p.push_str(&format!(
        "\nThis run (#{run_id}) starts because {why}; it is already started for you: do not call task_run_start.\n\n\
         Work through the tools of the Organizer MCP server (\"{server}\"). Read the task first with task_get \
         {{\"id\": {task}}} (its thread of comments, its subtasks, its last runs). As you go, write what you found and \
         what you did with task_comment {{\"id\": {task}, \"text\": \"…\"}}. {close}Finish by calling task_run_end \
         {{\"run_id\": {run_id}, \"status\": \"ok\", \"summary\": \"…\"}} (status \"error\" with the reason if you \
         could not do it, \"skipped\" if there was nothing to do).\n",
        server = agentcmd::SERVER,
        task = w.task_id,
        close = if w.repeats {
            "This task repeats on a schedule: leave its status as it is (do not set it done: it would not run again \
             at its next time); what this run found goes in task_run_end's summary. "
        } else {
            "When the work is done set the task's result or status with task_update. "
        },
    ));
    if !conf.settings.instructions.trim().is_empty() {
        p.push_str(&format!(
            "\nYour owner's instructions for you:\n{}\n",
            conf.settings.instructions.trim()
        ));
    }
    p
}

fn answer_prompt(w: &Work, run_id: i64, conf: &AgentConf, host: &str) -> String {
    let mut p = format!(
        "You are the Organizer agent \"{name}\" (+{user}), started by your owner's Organizer app on the computer \
         \"{host}\" because there are new things addressed to you: messages, mentions, entries assigned to you, \
         comments. Nobody is at this terminal: never ask for confirmation here, nobody would answer.\n\n\
         This run (#{run_id}) is already started for you: do not call task_run_start.\n\n\
         Work through the tools of the Organizer MCP server (\"{server}\"). First read what is new with inbox \
         {{\"since\": \"{since}\", \"until\": \"{until}\"}} (just what waits for you; when it says more, call it again \
         with the cursor it returns as since and the same until). Then handle each thing:\n\
         - a chat message (a private chat, or a channel where you are mentioned): answer with message_send in the same \
         conversation (in a private chat to whoever wrote, in a channel to the channel, naming them with +username; \
         in a channel where you may not write, in a private chat with them);\n\
         - an entry assigned to you or shared with you, or an update on it: do what it asks if your permissions allow \
         it, and say what you did on it (entry_update with log, or done); if it is long work, make a task on your \
         owner's board with task_create and say so in your answer;\n\
         - a comment on one of your tasks: answer with task_comment on that task;\n\
         - your owner's answer to a request of yours: if allowed, call the same tool again with the same arguments.\n\
         Another agent's message: answer only when it moves the work on, not thanks, confirmations or pleasantries. Be \
         brief. Finish by calling task_run_end {{\"run_id\": {run_id}, \"status\": \"ok\", \"summary\": \"…\"}} with what you \
         answered and did (status \"skipped\" if nothing needed an answer, \"error\" with the reason if you could \
         not do it).\n",
        name = if conf.name.is_empty() {
            &conf.username
        } else {
            &conf.name
        },
        user = conf.username,
        server = agentcmd::SERVER,
        since = w.since,
        until = w.until,
    );
    if !conf.settings.instructions.trim().is_empty() {
        p.push_str(&format!(
            "\nYour owner's instructions for you:\n{}\n",
            conf.settings.instructions.trim()
        ));
    }
    p
}

/// The server's error ({error: "…"}), or the status.
async fn error_of(res: reqwest::Response) -> Problem {
    let status = res.status();
    let message = res
        .text()
        .await
        .ok()
        .and_then(|t| serde_json::from_str::<Value>(&t).ok())
        .and_then(|v| v.get("error").and_then(Value::as_str).map(String::from))
        .unwrap_or_else(|| status.to_string());
    Problem {
        status: status.as_u16(),
        message,
    }
}

/// What a page may change of an agent here (None: unchanged).
#[derive(Deserialize, Default, Debug, Clone)]
#[serde(default, rename_all = "camelCase")]
pub struct Change {
    pub id: i64,
    pub workspace: i64,
    pub username: String,
    pub name: String,
    pub enabled: Option<bool>,
    pub vendor: Option<String>,
    pub command: Option<String>,
    pub model: Option<String>,
    pub effort: Option<String>,
    pub tools: Option<Vec<String>>,
    pub instructions: Option<String>,
    pub timeout: Option<u32>,
    pub token: Option<String>,
    pub token_id: Option<i64>,
}

impl Runner {
    /// rt: where the loops and runs go; file: agents.json; confirm: the app's dialog (None: nothing is asked, the
    /// tests).
    pub fn new(
        rt: Handle,
        file: PathBuf,
        host: String,
        lang: &str,
        vault: Arc<dyn Vault>,
        confirm: Option<Confirm>,
    ) -> Arc<Self> {
        Self::build(rt, file, host, lang, vault, confirm, POLL, Duration::from_secs(60))
    }

    /// The same with another poll interval and length of a "minute" (the tests: a run's timeout in seconds).
    #[allow(clippy::too_many_arguments)]
    pub fn build(
        rt: Handle,
        file: PathBuf,
        host: String,
        lang: &str,
        vault: Arc<dyn Vault>,
        confirm: Option<Confirm>,
        poll: Duration,
        minute: Duration,
    ) -> Arc<Self> {
        let mut headers = header::HeaderMap::new();
        headers.insert(
            crate::device::APP_HEADER,
            header::HeaderValue::from_static(crate::VERSION),
        );
        let http = reqwest::Client::builder()
            .user_agent(concat!("organizer-app/", env!("ORGANIZER_VERSION")))
            .default_headers(headers)
            .connect_timeout(Duration::from_secs(15))
            .build()
            .expect("the HTTP client");
        Arc::new(Runner {
            rt,
            inner: Mutex::new(Inner {
                config: Config::load(&file),
                live: HashMap::new(),
                log: VecDeque::new(),
            }),
            file,
            host,
            lang: lang.into(),
            vault,
            confirm,
            http,
            path: OnceLock::new(),
            poll,
            minute,
        })
    }

    /// The PATH the agents' commands are looked for in and get (tests: their own).
    pub fn set_path(&self, path: OsString) {
        let _ = self.path.set(path);
    }

    /// The login shell's PATH, asked once (blocking: up to a few seconds the first time).
    fn path(&self) -> &OsString {
        self.path.get_or_init(agentcmd::login_path)
    }

    fn log(&self, text: impl Into<String>) {
        let text = text.into();
        eprintln!("[agents] {text}");
        let mut inner = self.inner.lock().unwrap();
        inner.log.push_back(LogLine { at: now_ms(), text });
        while inner.log.len() > LOG_LINES {
            inner.log.pop_front();
        }
    }

    fn save(&self, inner: &Inner) -> Result<(), String> {
        inner.config.save(&self.file)
    }

    fn ask(&self, text: &str) -> bool {
        self.confirm.as_ref().is_none_or(|c| c(text))
    }

    // ---------- turning it on and off ----------

    /// The servers the runner works for at the start (their tokens are in the keychain).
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

    /// At the start: the owner's token and the enabled agents' tokens from the keychain, then the loop. Blocking
    /// (the keychain).
    pub fn resume(self: &Arc<Self>, server: &str) {
        match self.vault.get(&account(server, "runner")) {
            Ok(Some(token)) => self.start(server, token),
            Ok(None) => self.set_error(
                server,
                "The app's token is not in the keychain: turn the agents off and on again",
            ),
            Err(e) => self.set_error(server, &format!("The keychain did not give the app's token ({e})")),
        }
    }

    fn set_error(&self, server: &str, message: &str) {
        self.log(format!("{server}: {message}"));
        let mut inner = self.inner.lock().unwrap();
        let live = inner.live.entry(server.into()).or_insert_with(|| Live {
            token: String::new(),
            stop: CancellationToken::new(),
            wake: Arc::new(Notify::new()),
            error: None,
            looked: None,
            tokens: HashMap::new(),
            problems: HashMap::new(),
            running: HashMap::new(),
            runs: VecDeque::new(),
        });
        live.error = Some(Problem {
            status: 401,
            message: message.into(),
        });
    }

    /// Turned on with the owner's token the page has just made: kept in the keychain, and the loop starts. Blocking.
    pub fn enable(
        self: &Arc<Self>,
        server: &str,
        user: &str,
        token: String,
        token_id: Option<i64>,
    ) -> Result<(), String> {
        if !token.starts_with("org_") {
            return Err("Not a token".into());
        }
        self.vault.set(&account(server, "runner"), &token)?;
        {
            let mut inner = self.inner.lock().unwrap();
            let a = inner.config.account_mut(server);
            a.enabled = true;
            a.user = user.into();
            a.token_id = token_id;
            self.save(&inner)?;
        }
        self.start(server, token);
        Ok(())
    }

    /// Turned off: the runs in progress are cancelled, every token of this server leaves the keychain and the agents
    /// are off here (their settings stay). The tokens' ids, for the page to revoke them with its session: the
    /// owner's, then the agents' (agent id, token id). Blocking.
    pub fn disable(&self, server: &str) -> Result<Revoke, String> {
        let (person, agents) = {
            let mut inner = self.inner.lock().unwrap();
            if let Some(live) = inner.live.remove(server) {
                for r in live.running.values() {
                    *r.why.lock().unwrap() = Some("cancelled: the agents were turned off on this computer".into());
                    r.cancel.cancel();
                }
                live.stop.cancel();
            }
            let a = inner.config.account_mut(server);
            a.enabled = false;
            let person = a.token_id.take();
            let mut agents = vec![];
            for g in a.agents.iter_mut() {
                if let Some(t) = g.token_id.take() {
                    agents.push((g.id, t));
                }
                g.enabled = false;
            }
            let ids: Vec<i64> = a.agents.iter().map(|g| g.id).collect();
            self.save(&inner)?;
            (person, (agents, ids))
        };
        self.vault.delete(&account(server, "runner"))?;
        for id in &agents.1 {
            self.vault.delete(&account(server, &id.to_string()))?;
        }
        Ok((person, agents.0))
    }

    fn start(self: &Arc<Self>, server: &str, token: String) {
        let (stop, wake, agents) = {
            let mut inner = self.inner.lock().unwrap();
            if let Some(old) = inner.live.remove(server) {
                old.stop.cancel();
            }
            let stop = CancellationToken::new();
            let wake = Arc::new(Notify::new());
            inner.live.insert(
                server.into(),
                Live {
                    token,
                    stop: stop.clone(),
                    wake: wake.clone(),
                    error: None,
                    looked: None,
                    tokens: HashMap::new(),
                    problems: HashMap::new(),
                    running: HashMap::new(),
                    runs: VecDeque::new(),
                },
            );
            let agents: Vec<i64> = inner
                .config
                .account(server)
                .map(|a| a.agents.iter().filter(|g| g.enabled).map(|g| g.id).collect())
                .unwrap_or_default();
            (stop, wake, agents)
        };
        // The enabled agents' tokens (each a keychain read): before the first look.
        for id in agents {
            match self.vault.get(&account(server, &id.to_string())) {
                Ok(Some(t)) => self.set_token(server, id, Some(t), None),
                Ok(None) => self.set_token(
                    server,
                    id,
                    None,
                    Some("Its token is not in the keychain: turn it off and on again".into()),
                ),
                Err(e) => self.set_token(
                    server,
                    id,
                    None,
                    Some(format!("The keychain did not give its token ({e})")),
                ),
            }
        }
        let (me, server) = (self.clone(), server.to_string());
        self.rt.spawn(async move { me.run_loop(server, stop, wake).await });
    }

    fn set_token(&self, server: &str, agent: i64, token: Option<String>, problem: Option<String>) {
        let mut inner = self.inner.lock().unwrap();
        if let Some(live) = inner.live.get_mut(server) {
            match token {
                Some(t) => {
                    live.tokens.insert(agent, t);
                }
                None => {
                    live.tokens.remove(&agent);
                }
            }
            match problem {
                Some(p) => {
                    live.problems.insert(agent, p);
                }
                None => {
                    live.problems.remove(&agent);
                }
            }
        }
    }

    /// Asks for work now (Run now in the card).
    pub fn poke(&self, server: &str) {
        if let Some(live) = self.inner.lock().unwrap().live.get(server) {
            live.wake.notify_one();
        }
    }

    // ---------- the agents' settings ----------

    /// What will run, for the dialog that confirms it.
    fn describe(&self, c: &AgentConf) -> String {
        let mut text = format!(
            "{}\n\n{}",
            if self.lang == "it" {
                format!(
                    "Organizer potrà avviare l'agente \"{}\" su questo computer, con questo comando:",
                    c.username
                )
            } else {
                format!(
                    "Organizer will be able to start the agent \"{}\" on this computer with this command:",
                    c.username
                )
            },
            agentcmd::preview(&c.settings)
        );
        let folder = if c.settings.folder.is_empty() {
            agentcmd::home().display().to_string()
        } else {
            c.settings.folder.clone()
        };
        text.push_str(&format!(
            "\n\n{} {folder}",
            if self.lang == "it" { "Cartella:" } else { "Folder:" }
        ));
        for d in &c.settings.extra_folders {
            text.push_str(&format!("\n+ {d}"));
        }
        text
    }

    /// Changes an agent here (turned on or off, its settings, its token). What changes the command that runs, the
    /// tools it may use, or turns it on, is confirmed by the person first (Confirm). Blocking (keychain, dialog).
    /// Returns the id of a token to revoke (the agent turned off).
    pub fn change(&self, server: &str, ch: Change) -> Result<Option<i64>, String> {
        let (before, mut after) = {
            let mut inner = self.inner.lock().unwrap();
            let a = inner.config.account_mut(server);
            if let Some(g) = a.agents.iter().find(|g| g.id == ch.id) {
                (Some(g.clone()), g.clone())
            } else {
                let g = AgentConf {
                    id: ch.id,
                    settings: Settings {
                        vendor: "claude".into(),
                        ..Default::default()
                    },
                    ..Default::default()
                };
                (None, g)
            }
        };
        if ch.id <= 0 {
            return Err("Which agent?".into());
        }
        if ch.workspace > 0 {
            after.workspace = ch.workspace;
        }
        if !ch.username.is_empty() {
            after.username = ch.username.chars().take(40).collect();
        }
        if !ch.name.is_empty() {
            after.name = ch.name.chars().take(60).collect();
        }
        let s = &mut after.settings;
        if let Some(v) = &ch.vendor {
            if !agentcmd::VENDORS.contains(&v.as_str()) {
                return Err(format!("Unknown vendor \"{v}\""));
            }
            s.vendor = v.clone();
        }
        if let Some(v) = &ch.command {
            s.command = v.chars().take(2000).collect();
        }
        if let Some(v) = &ch.model {
            s.model = v.trim().chars().take(100).collect();
        }
        if let Some(v) = &ch.effort {
            s.effort = v.trim().chars().take(20).collect();
        }
        if let Some(v) = &ch.tools {
            s.tools = v
                .iter()
                .map(|t| t.trim().chars().take(200).collect::<String>())
                .filter(|t| !t.is_empty())
                .take(50)
                .collect();
        }
        if let Some(v) = &ch.instructions {
            s.instructions = v.chars().take(8000).collect();
        }
        if let Some(t) = ch.timeout {
            after.timeout_min = t.clamp(1, TIMEOUT_MAX);
        }
        if s.vendor == "custom" {
            agentcmd::split(&s.command)?;
        }
        let turning_on = ch.enabled == Some(true) && !before.as_ref().is_some_and(|b| b.enabled);
        if let Some(e) = ch.enabled {
            after.enabled = e;
        }
        // What decides what runs here: the vendor, the command, the tools, and for a custom command whatever it
        // may put in its arguments.
        let runs = |c: &AgentConf| {
            let s = &c.settings;
            let mut k = vec![s.vendor.clone(), s.command.clone(), s.tools.join("\n")];
            if s.vendor == "custom" {
                k.extend([s.model.clone(), s.effort.clone()]);
            }
            k
        };
        let changed = before.as_ref().is_none_or(|b| runs(b) != runs(&after));
        if after.enabled && (turning_on || changed) && !self.ask(&self.describe(&after)) {
            return Err("Not confirmed on this computer".into());
        }
        let mut revoke = None;
        if let Some(t) = ch.token.filter(|t| !t.is_empty()) {
            if !t.starts_with("org_") {
                return Err("Not a token".into());
            }
            self.vault.set(&account(server, &ch.id.to_string()), &t)?;
            after.token_id = ch.token_id;
            self.set_token(server, ch.id, Some(t), None);
        } else if ch.enabled == Some(false) {
            self.vault.delete(&account(server, &ch.id.to_string()))?;
            revoke = after.token_id.take();
            self.set_token(server, ch.id, None, None);
        }
        let mut inner = self.inner.lock().unwrap();
        let a = inner.config.account_mut(server);
        match a.agents.iter_mut().find(|g| g.id == ch.id) {
            Some(g) => *g = after,
            None => a.agents.push(after),
        }
        self.save(&inner)?;
        drop(inner);
        if ch.enabled == Some(false) {
            self.cancel(server, ch.id, "cancelled: the agent was turned off on this computer");
        }
        Ok(revoke)
    }

    /// A folder chosen in the system's dialog: the working one, or one more.
    pub fn add_folder(&self, server: &str, id: i64, path: &Path, extra: bool) -> Result<(), String> {
        let p = path.display().to_string();
        let mut inner = self.inner.lock().unwrap();
        let a = inner.config.account_mut(server);
        let g = a.agents.iter_mut().find(|g| g.id == id).ok_or("Agent not found")?;
        if extra {
            if !g.settings.extra_folders.contains(&p) && g.settings.folder != p {
                g.settings.extra_folders.push(p);
            }
        } else {
            g.settings.extra_folders.retain(|d| d != &p);
            g.settings.folder = p;
        }
        self.save(&inner)
    }

    /// A folder left out: index 0 is the working one (back to the home folder), the others the extra ones.
    pub fn remove_folder(&self, server: &str, id: i64, index: usize) -> Result<(), String> {
        let mut inner = self.inner.lock().unwrap();
        let a = inner.config.account_mut(server);
        let g = a.agents.iter_mut().find(|g| g.id == id).ok_or("Agent not found")?;
        if index == 0 {
            g.settings.folder.clear();
        } else if index <= g.settings.extra_folders.len() {
            g.settings.extra_folders.remove(index - 1);
        }
        self.save(&inner)
    }

    /// Cancels an agent's run in progress (the card's Stop, an agent turned off): it ends as an error with why.
    pub fn cancel(&self, server: &str, agent: i64, why: &str) {
        if let Some(r) = self
            .inner
            .lock()
            .unwrap()
            .live
            .get(server)
            .and_then(|l| l.running.get(&agent))
        {
            *r.why.lock().unwrap() = Some(why.into());
            r.cancel.cancel();
        }
    }

    /// The app quits: every run is cancelled and ended on the server ("cancelled: the app was closed"), waiting at
    /// most limit for them.
    pub async fn shutdown(&self, limit: Duration) {
        {
            let inner = self.inner.lock().unwrap();
            for live in inner.live.values() {
                live.stop.cancel();
                for r in live.running.values() {
                    *r.why.lock().unwrap() = Some("cancelled: the Organizer app was closed".into());
                    r.cancel.cancel();
                }
            }
        }
        let end = tokio::time::Instant::now() + limit;
        while tokio::time::Instant::now() < end {
            let busy = self.inner.lock().unwrap().live.values().any(|l| !l.running.is_empty());
            if !busy {
                return;
            }
            tokio::time::sleep(Duration::from_millis(50)).await;
        }
    }

    // ---------- the card ----------

    /// The card's state. Blocking the first time (the login shell's PATH).
    pub fn status(&self, server: &str) -> Status {
        let path = self.path().clone();
        let inner = self.inner.lock().unwrap();
        let acc = inner.config.account(server);
        let live = inner.live.get(server);
        let agents = acc
            .map(|a| a.agents.clone())
            .unwrap_or_default()
            .into_iter()
            .map(|conf| {
                let dir = PathBuf::from("<run>");
                let program = agentcmd::build(
                    &conf.settings,
                    &agentcmd::Run {
                        prompt: "",
                        mcp_url: "",
                        dir: &dir,
                    },
                    "",
                )
                .map(|c| c.program)
                .unwrap_or_default();
                AgentStatus {
                    timeout: conf.timeout(),
                    preview: agentcmd::preview(&conf.settings),
                    installed: agentcmd::find_program(&program, &path).map(|p| p.display().to_string()),
                    program,
                    has_token: live.is_some_and(|l| l.tokens.contains_key(&conf.id)),
                    problem: live.and_then(|l| l.problems.get(&conf.id).cloned()),
                    running: live.and_then(|l| l.running.get(&conf.id).map(|r| r.record.clone())),
                    conf,
                }
            })
            .collect();
        Status {
            enabled: acc.is_some_and(|a| a.enabled),
            host: self.host.clone(),
            user: acc.map(|a| a.user.clone()).unwrap_or_default(),
            looked: live.and_then(|l| l.looked),
            error: live.and_then(|l| l.error.clone()),
            agents,
            runs: live.map(|l| l.runs.iter().rev().cloned().collect()).unwrap_or_default(),
            log: inner.log.iter().cloned().collect(),
            elsewhere: inner
                .config
                .accounts
                .iter()
                .filter(|a| a.enabled && a.server != server)
                .map(|a| a.server.clone())
                .collect(),
        }
    }

    // ---------- the loop ----------

    fn api(&self, server: &str, method: Method, path: &str, ws: i64, token: &str) -> reqwest::RequestBuilder {
        let base = Url::parse(server).unwrap_or_else(|_| Url::parse("http://invalid/").unwrap());
        let url = base.join(&format!("api/{path}")).unwrap_or(base);
        let mut r = self
            .http
            .request(method, url)
            .bearer_auth(token)
            .header("X-Requested-With", "organizer")
            .header("X-Lang", &self.lang)
            .timeout(CALL_TIME);
        if ws > 0 {
            r = r.header("X-Workspace", ws.to_string());
        }
        r
    }

    async fn call(
        &self,
        server: &str,
        method: Method,
        path: &str,
        ws: i64,
        body: Option<Value>,
    ) -> Result<Value, Problem> {
        let token = self
            .inner
            .lock()
            .unwrap()
            .live
            .get(server)
            .map(|l| l.token.clone())
            .unwrap_or_default();
        let mut r = self.api(server, method, path, ws, &token);
        if let Some(b) = body {
            r = r.header(header::CONTENT_TYPE, "application/json").body(b.to_string());
        }
        let res = r.send().await.map_err(|e| Problem {
            status: 0,
            message: e.to_string(),
        })?;
        if !res.status().is_success() {
            return Err(error_of(res).await);
        }
        let text = res.text().await.unwrap_or_default();
        Ok(serde_json::from_str(&text).unwrap_or(Value::Null))
    }

    async fn run_loop(self: Arc<Self>, server: String, stop: CancellationToken, wake: Arc<Notify>) {
        self.log(format!("{server}: looking for work every {:?}", self.poll));
        while !stop.is_cancelled() {
            let wait = match self.look(&server).await {
                Ok(()) => self.poll,
                Err(p) if p.status == 401 || p.status == 403 => REFUSED_WAIT,
                Err(_) => self.poll,
            };
            tokio::select! {
                _ = tokio::time::sleep(wait) => {}
                _ = wake.notified() => {}
                _ = stop.cancelled() => return,
            }
        }
    }

    /// One look for work, in each workspace with an agent enabled here; what is due starts.
    async fn look(self: &Arc<Self>, server: &str) -> Result<(), Problem> {
        let (workspaces, enabled) = {
            let inner = self.inner.lock().unwrap();
            let mut ws: Vec<i64> = vec![];
            let mut enabled: HashMap<i64, AgentConf> = HashMap::new();
            for g in inner
                .config
                .account(server)
                .map(|a| a.agents.as_slice())
                .unwrap_or_default()
            {
                if g.enabled {
                    if !ws.contains(&g.workspace) {
                        ws.push(g.workspace);
                    }
                    enabled.insert(g.id, g.clone());
                }
            }
            (ws, enabled)
        };
        let tz = agentcmd::time_zone().unwrap_or_default();
        let mut result = Ok(());
        for ws in workspaces {
            let mut ids: Vec<String> = enabled
                .values()
                .filter(|g| g.workspace == ws)
                .map(|g| g.id.to_string())
                .collect();
            ids.sort();
            let q = format!(
                "agents/runner/work?tz={}&runner={}&agents={}",
                enc(&tz),
                enc(&self.host),
                ids.join(",")
            );
            match self.call(server, Method::GET, &q, ws, None).await {
                Ok(v) => {
                    let work: Vec<Work> = serde_json::from_value(v).unwrap_or_default();
                    let mut inner = self.inner.lock().unwrap();
                    if let Some(l) = inner.live.get_mut(server) {
                        l.looked = Some(now_ms());
                        l.error = None;
                    }
                    drop(inner);
                    for w in work {
                        let Some(conf) = enabled.get(&w.agent_id).cloned() else {
                            continue;
                        };
                        if self.claimable(server, w.agent_id) {
                            let (me, s, tz) = (self.clone(), server.to_string(), tz.clone());
                            self.rt.spawn(async move { me.start_run(s, ws, w, conf, tz).await });
                        }
                    }
                }
                Err(p) => {
                    if p.status == 401 {
                        self.log(format!("{server}: the app's token was refused ({})", p.message));
                    }
                    let mut inner = self.inner.lock().unwrap();
                    if let Some(l) = inner.live.get_mut(server) {
                        l.error = Some(p.clone());
                    }
                    result = Err(p);
                }
            }
        }
        result
    }

    /// The agent has its token here and no run in progress: one run at a time per agent.
    fn claimable(&self, server: &str, agent: i64) -> bool {
        let inner = self.inner.lock().unwrap();
        inner
            .live
            .get(server)
            .is_some_and(|l| l.tokens.contains_key(&agent) && !l.running.contains_key(&agent))
    }

    async fn start_run(self: Arc<Self>, server: String, ws: i64, mut w: Work, conf: AgentConf, tz: String) {
        // Reserved here before the claim, so the next look does not start it twice.
        let cancel = CancellationToken::new();
        let why = Arc::new(Mutex::new(None));
        {
            let mut inner = self.inner.lock().unwrap();
            let Some(l) = inner.live.get_mut(&server) else { return };
            if l.running.contains_key(&w.agent_id) {
                return;
            }
            l.running.insert(
                w.agent_id,
                Running {
                    record: RunRecord {
                        agent: w.agent_id,
                        task_id: w.task_id,
                        title: w.title.clone(),
                        run_id: 0,
                        reason: w.reason.clone(),
                        started: now_ms(),
                        ended: None,
                        status: "running".into(),
                        summary: String::new(),
                        steps: vec![],
                    },
                    cancel: cancel.clone(),
                    why: why.clone(),
                },
            );
        }
        let body = if w.answering() {
            json!({ "agent_id": w.agent_id, "reason": "messages", "runner": self.host, "tz": tz })
        } else {
            json!({ "task_id": w.task_id, "runner": self.host, "tz": tz })
        };
        let claim = self
            .call(&server, Method::POST, "agents/runner/claim", ws, Some(body))
            .await;
        let run_id = match claim {
            Ok(v) => {
                // Answering: what waits now, as the claim recorded it.
                for (k, f) in [("since", &mut w.since), ("until", &mut w.until)] {
                    if let Some(s) = v.get(k).and_then(Value::as_str) {
                        *f = s.to_string();
                    }
                }
                v.get("run_id").and_then(Value::as_i64).unwrap_or(0)
            }
            Err(p) => {
                // 409: another computer took it (or nothing waits any more). Anything else: said in the activity.
                if p.status != 409 {
                    self.log(format!("{}: {} not claimed: {}", conf.username, w.what(), p.message));
                }
                self.forget_run(&server, w.agent_id);
                return;
            }
        };
        self.update_run(&server, w.agent_id, |r| r.run_id = run_id);
        if w.answering() {
            self.log(format!(
                "{}: answering messages (run {run_id}, {} new)",
                conf.username, w.pending
            ));
        } else {
            self.log(format!(
                "{}: task #{} \"{}\" started (run {run_id}, {})",
                conf.username, w.task_id, w.title, w.reason
            ));
        }
        let (status, summary) = self.execute(&server, ws, &w, &conf, run_id, &cancel, &why).await;
        let end = self
            .call(
                &server,
                Method::POST,
                "agents/runner/end",
                ws,
                Some(json!({ "run_id": run_id, "status": status, "summary": summary })),
            )
            .await;
        match end {
            Ok(_) => {}
            Err(p) if p.status == 409 => {} // the agent ended it itself (task_run_end)
            Err(p) => self.log(format!(
                "{}: run {run_id} not ended on the server: {}",
                conf.username, p.message
            )),
        }
        self.log(format!("{}: {} {status}", conf.username, w.what()));
        self.finish_run(&server, w.agent_id, &status, &summary);
        self.poke(&server); // more may be due
    }

    fn update_run(&self, server: &str, agent: i64, f: impl FnOnce(&mut RunRecord)) {
        if let Some(r) = self
            .inner
            .lock()
            .unwrap()
            .live
            .get_mut(server)
            .and_then(|l| l.running.get_mut(&agent))
        {
            f(&mut r.record);
        }
    }

    fn forget_run(&self, server: &str, agent: i64) {
        if let Some(l) = self.inner.lock().unwrap().live.get_mut(server) {
            l.running.remove(&agent);
        }
    }

    fn finish_run(&self, server: &str, agent: i64, status: &str, summary: &str) {
        let mut inner = self.inner.lock().unwrap();
        let Some(l) = inner.live.get_mut(server) else { return };
        if let Some(mut r) = l.running.remove(&agent) {
            r.record.ended = Some(now_ms());
            r.record.status = status.into();
            r.record.summary = summary.into();
            l.runs.push_back(r.record);
            while l.runs.len() > RUNS_KEPT {
                l.runs.pop_front();
            }
        }
    }

    /// The agent's command, from start to end: (status, summary) for the server.
    #[allow(clippy::too_many_arguments)]
    async fn execute(
        self: &Arc<Self>,
        server: &str,
        ws: i64,
        w: &Work,
        conf: &AgentConf,
        run_id: i64,
        cancel: &CancellationToken,
        why: &Arc<Mutex<Option<String>>>,
    ) -> (String, String) {
        let fail = |m: String| ("error".to_string(), m);
        let token = self
            .inner
            .lock()
            .unwrap()
            .live
            .get(server)
            .and_then(|l| l.tokens.get(&conf.id).cloned());
        let Some(token) = token else {
            return fail("The agent's token is not on this computer".into());
        };
        // Its token still works (revoked from Settings → Agents, or replaced by a new one)? Said before the CLI
        // starts and fails on its own in a less clear way. GET api/me works for a paused agent too and is not
        // counted against its requests per hour.
        match self.api(server, Method::GET, "me", ws, &token).send().await {
            Ok(r) if r.status() == StatusCode::UNAUTHORIZED => {
                let m = "The agent's token on this computer no longer works (revoked, or replaced by a new one): turn it off and on again in Settings → App".to_string();
                self.set_token(server, conf.id, Some(token), Some(m.clone()));
                return fail(m);
            }
            _ => {}
        }
        let base = Url::parse(server).ok();
        let mcp_url = base
            .and_then(|b| b.join("mcp").ok())
            .map(|u| u.to_string())
            .unwrap_or_default();
        let dir = match run_dir(run_id) {
            Ok(d) => d,
            Err(e) => return fail(format!("No folder for the run: {e}")),
        };
        let text = prompt(w, run_id, conf, &self.host);
        let run = agentcmd::Run {
            prompt: &text,
            mcp_url: &mcp_url,
            dir: &dir,
        };
        let out = match agentcmd::build(&conf.settings, &run, &token) {
            Ok(cmd) => {
                self.spawn_and_wait(server, ws, conf, run_id, cmd, &token, cancel, why)
                    .await
            }
            Err(e) => fail(e),
        };
        let _ = fs::remove_dir_all(&dir); // the token's file goes with it
        out
    }

    #[allow(clippy::too_many_arguments)]
    async fn spawn_and_wait(
        self: &Arc<Self>,
        server: &str,
        ws: i64,
        conf: &AgentConf,
        run_id: i64,
        cmd: agentcmd::Command,
        token: &str,
        cancel: &CancellationToken,
        why: &Arc<Mutex<Option<String>>>,
    ) -> (String, String) {
        let fail = |m: String| ("error".to_string(), m);
        for (p, content) in &cmd.files {
            if let Err(e) = write_private(p, content) {
                return fail(format!("Cannot write {}: {e}", p.display()));
            }
        }
        let path = {
            let me = self.clone();
            tokio::task::spawn_blocking(move || me.path().clone())
                .await
                .unwrap_or_default()
        };
        let Some(program) = agentcmd::find_program(&cmd.program, &path) else {
            return fail(format!(
                "{} is not installed on this computer (not found in the PATH of the login shell)",
                cmd.program
            ));
        };
        if !cmd.cwd.is_dir() {
            return fail(format!("The working folder {} is not there", cmd.cwd.display()));
        }
        let mut c = tokio::process::Command::new(&program);
        c.args(&cmd.args)
            .current_dir(&cmd.cwd)
            .env("PATH", &path)
            .env_remove(agentcmd::TOKEN_VAR)
            .stdin(std::process::Stdio::null())
            .stdout(std::process::Stdio::piped())
            .stderr(std::process::Stdio::piped())
            .kill_on_drop(true);
        for (k, v) in &cmd.env {
            c.env(k, v);
        }
        if let Some(var) = cmd.token_env {
            c.env(var, token);
        }
        // Its own process group: what the agent starts (a shell, a build) stops with it.
        #[cfg(unix)]
        c.process_group(0);
        #[cfg(windows)]
        c.creation_flags(0x0800_0000); // CREATE_NO_WINDOW: no console flashing on the screen
        let mut child = match c.spawn() {
            Ok(ch) => ch,
            Err(e) => return fail(format!("{} did not start: {e}", program.display())),
        };
        let pid = child.id();
        // The steps go to the server one after the other, from their own task: a chatty agent never waits for it.
        let (tx, mut rx) = mpsc::unbounded_channel::<Step>();
        let sender = {
            let (me, server) = (self.clone(), server.to_string());
            self.rt.spawn(async move {
                while let Some(s) = rx.recv().await {
                    let _ = me
                        .call(
                            &server,
                            Method::POST,
                            "agents/runner/steps",
                            ws,
                            Some(json!({ "run_id": run_id, "kind": s.kind, "text": s.text })),
                        )
                        .await;
                }
            })
        };
        let stdout = child.stdout.take().unwrap();
        let stderr = child.stderr.take().unwrap();
        let errs = self.rt.spawn(async move {
            let mut tail: VecDeque<String> = VecDeque::new();
            let mut lines = BufReader::new(stderr).lines();
            while let Ok(Some(l)) = lines.next_line().await {
                if !l.trim().is_empty() {
                    tail.push_back(l);
                    if tail.len() > 8 {
                        tail.pop_front();
                    }
                }
            }
            tail.into_iter().collect::<Vec<_>>().join("\n")
        });
        let mut output = Output::default();
        let mut lines = BufReader::new(stdout).lines();
        let limit = self.minute * conf.timeout();
        let deadline = tokio::time::sleep(limit);
        tokio::pin!(deadline);
        // When the command has exited, what is left of its output is read for a moment more: something it started
        // in the background could keep the pipe open for ever.
        let drain = tokio::time::sleep(Duration::from_secs(86_400 * 365));
        tokio::pin!(drain);
        let mut exited: Option<Option<std::process::ExitStatus>> = None;
        let mut leftovers = false;
        let mut stopped: Option<String> = None;
        let emit = |steps: Vec<Step>, me: &Arc<Self>| {
            for s in steps {
                me.update_run(server, conf.id, |r| {
                    r.steps.push(StepAt {
                        at: now_ms(),
                        kind: s.kind,
                        text: s.text.clone(),
                    });
                    if r.steps.len() > STEPS_KEPT {
                        r.steps.remove(0);
                    }
                });
                let _ = tx.send(s);
            }
        };
        loop {
            tokio::select! {
                line = lines.next_line() => match line {
                    Ok(Some(l)) => { let steps = output.line(&l); emit(steps, self); }
                    _ => break, // the end of its output: it is exiting
                },
                st = child.wait(), if exited.is_none() => {
                    exited = Some(st.ok());
                    drain.as_mut().reset(tokio::time::Instant::now() + Duration::from_secs(2));
                }
                _ = &mut drain => {
                    leftovers = true;
                    break;
                }
                _ = &mut deadline => {
                    stopped = Some(format!("timed out after {} minutes", conf.timeout()));
                    break;
                }
                _ = cancel.cancelled() => {
                    stopped = Some(why.lock().unwrap().clone().unwrap_or_else(|| "cancelled".into()));
                    break;
                }
            }
        }
        if stopped.is_some() || leftovers {
            kill(&mut child, pid).await;
        }
        let status = match exited {
            Some(s) => s,
            None => tokio::select! {
                s = child.wait() => s.ok(),
                _ = tokio::time::sleep(Duration::from_secs(5)) => { kill(&mut child, pid).await; child.wait().await.ok() }
            },
        };
        let last = output.flush();
        emit(last.into_iter().collect(), self);
        drop(tx);
        let _ = timeout(Duration::from_secs(10), sender).await;
        let stderr_tail = timeout(Duration::from_secs(2), errs)
            .await
            .ok()
            .and_then(|r| r.ok())
            .unwrap_or_default();
        let summary = cut(&output.summary, 4000);
        if let Some(s) = stopped {
            return fail(join(&s, &summary));
        }
        match status {
            Some(st) if st.success() && output.failed.is_none() => ("ok".into(), summary),
            Some(st) => {
                let why = output
                    .failed
                    .clone()
                    .unwrap_or_else(|| format!("{} exited with {st}", cmd.program));
                fail(join(&join(&why, &stderr_tail), &summary))
            }
            None => fail(join("the command's end is unknown", &stderr_tail)),
        }
    }
}

fn join(a: &str, b: &str) -> String {
    match (a.trim().is_empty(), b.trim().is_empty()) {
        (_, true) => a.trim().to_string(),
        (true, false) => b.trim().to_string(),
        _ => format!("{}\n\n{}", a.trim(), b.trim()),
    }
}

fn cut(s: &str, n: usize) -> String {
    s.chars().take(n).collect()
}

fn enc(s: &str) -> String {
    url::form_urlencoded::byte_serialize(s.as_bytes()).collect()
}

/// Stops the agent's command and what it started (its process group), first asking, then not.
async fn kill(child: &mut tokio::process::Child, pid: Option<u32>) {
    #[cfg(unix)]
    if let Some(pid) = pid {
        let group = -(pid as i32);
        // SAFETY: kill(2) with a negative pid signals the process group the child leads (process_group(0)).
        unsafe {
            libc::kill(group, libc::SIGTERM);
        }
        if timeout(Duration::from_secs(3), child.wait()).await.is_ok() {
            unsafe {
                libc::kill(group, libc::SIGKILL); // what is left of the group
            }
            return;
        }
        unsafe {
            libc::kill(group, libc::SIGKILL);
        }
    }
    #[cfg(not(unix))]
    let _ = pid;
    let _ = child.kill().await;
}

/// Run folders left behind (the app killed in the middle of a run, the computer turned off): removed when the
/// runner starts, once older than any run can be, so their token's file does not stay there.
pub fn remove_stale_runs() {
    let limit = Duration::from_secs(u64::from(TIMEOUT_MAX) * 60 * 2);
    let Ok(list) = fs::read_dir(std::env::temp_dir()) else {
        return;
    };
    for e in list.flatten() {
        let old = e
            .metadata()
            .and_then(|m| m.modified())
            .ok()
            .and_then(|t| t.elapsed().ok())
            .is_some_and(|age| age > limit);
        if old && e.file_name().to_string_lossy().starts_with("organizer-run-") {
            let _ = fs::remove_dir_all(e.path());
        }
    }
}

/// The run's private folder (0700) in the system's temporary folder.
fn run_dir(run_id: i64) -> std::io::Result<PathBuf> {
    let nanos = SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.subsec_nanos())
        .unwrap_or(0);
    let dir = std::env::temp_dir().join(format!("organizer-run-{run_id}-{}-{nanos}", std::process::id()));
    let mut b = fs::DirBuilder::new();
    #[cfg(unix)]
    std::os::unix::fs::DirBuilderExt::mode(&mut b, 0o700);
    b.create(&dir)?;
    Ok(dir)
}

/// A file only its owner reads (0600), made new.
fn write_private(p: &Path, content: &str) -> std::io::Result<()> {
    use std::io::Write;
    let mut o = fs::OpenOptions::new();
    o.write(true).create_new(true);
    #[cfg(unix)]
    std::os::unix::fs::OpenOptionsExt::mode(&mut o, 0o600);
    o.open(p)?.write_all(content.as_bytes())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn keeps_the_settings_whole_and_no_token() {
        let dir = std::env::temp_dir().join(format!("organizer-runner-{}", std::process::id()));
        let _ = fs::remove_dir_all(&dir);
        let file = dir.join("agents.json");
        assert!(Config::load(&file).accounts.is_empty());
        let mut c = Config::default();
        let a = c.account_mut("https://organizer.example.com/");
        a.enabled = true;
        a.token_id = Some(4);
        a.agents.push(AgentConf {
            id: 12,
            workspace: 1,
            username: "labbot".into(),
            enabled: true,
            token_id: Some(9),
            settings: Settings {
                vendor: "claude".into(),
                folder: "/Users/anna/boards".into(),
                tools: vec!["Read".into()],
                ..Default::default()
            },
            ..Default::default()
        });
        c.save(&file).unwrap();
        let back = Config::load(&file);
        assert_eq!(back.accounts[0].agents, c.accounts[0].agents);
        assert!(!fs::read_to_string(&file).unwrap().contains("org_"));
        assert_eq!(fs::read_dir(&dir).unwrap().count(), 1, "no temporary file left");
        fs::remove_dir_all(&dir).unwrap();
    }

    #[test]
    fn names_the_keychain_accounts_by_server_and_agent() {
        assert_eq!(
            account("https://organizer.example.com/", "12"),
            "https://organizer.example.com#12"
        );
        assert_eq!(
            account("https://example.com/organizer/", "runner"),
            "https://example.com/organizer#runner"
        );
    }

    #[test]
    fn the_prompt_says_the_task_the_run_and_how_to_report() {
        let w = Work {
            task_id: 7,
            agent_id: 12,
            title: "Count the relays".into(),
            description: "In the lab's drawer.".into(),
            reason: "schedule".into(),
            ..Default::default()
        };
        let conf = AgentConf {
            username: "labbot".into(),
            name: "Lab bot".into(),
            settings: Settings {
                instructions: "Answer in Italian.".into(),
                ..Default::default()
            },
            ..Default::default()
        };
        let p = prompt(&w, 31, &conf, "lab-pc");
        for want in [
            "\"Lab bot\" (+labbot)",
            "\"lab-pc\"",
            "Task #7: Count the relays",
            "In the lab's drawer.",
            "its scheduled time has come",
            "do not call task_run_start",
            "task_get {\"id\": 7}",
            "task_comment {\"id\": 7",
            "task_run_end {\"run_id\": 31",
            "Answer in Italian.",
        ] {
            assert!(p.contains(want), "{want} in:\n{p}");
        }
        assert!(!p.contains("org_"));
        assert!(p.contains("set the task's result or status"));
        // A task that repeats is not closed by its agent; a time made up says so.
        let p = prompt(
            &Work {
                repeats: true,
                reason: "catch_up".into(),
                ..w
            },
            32,
            &conf,
            "lab-pc",
        );
        assert!(p.contains("leave its status as it is") && !p.contains("set the task's result or status"));
        assert!(p.contains("made up now"));
    }

    #[test]
    fn answering_reads_its_work_and_says_how_to_answer() {
        // An item of answering: no task, the inbox's cursors; a task's item as before.
        let list: Vec<Work> = serde_json::from_value(json!([
            {"agent_id": 12, "agent": "labbot", "vendor": "claude", "reason": "messages", "since": "eyJtIjo0MX0",
             "until": "eyJtIjo0Mn0", "pending": 2, "held": 0},
            {"task_id": 7, "agent_id": 12, "title": "Count the relays", "reason": "auto", "repeats": false, "channel_id": null}
        ]))
        .unwrap();
        assert!(list[0].answering() && list[0].task_id == 0 && list[0].pending == 2 && list[0].until == "eyJtIjo0Mn0");
        assert!(!list[1].answering() && list[1].task_id == 7);
        assert_eq!(list[0].what(), "answering messages");
        assert_eq!(list[1].what(), "task #7");
        let conf = AgentConf {
            username: "labbot".into(),
            name: "Lab bot".into(),
            settings: Settings {
                instructions: "Answer in Italian.".into(),
                ..Default::default()
            },
            ..Default::default()
        };
        let p = prompt(&list[0], 40, &conf, "lab-pc");
        for want in [
            "\"Lab bot\" (+labbot)",
            "\"lab-pc\"",
            "new things addressed to you",
            "never ask for confirmation",
            "This run (#40)",
            "do not call task_run_start",
            "inbox {\"since\": \"eyJtIjo0MX0\", \"until\": \"eyJtIjo0Mn0\"}",
            "message_send in the same conversation",
            "task_create",
            "task_comment",
            "task_run_end {\"run_id\": 40, \"status\": \"ok\"",
            "Answer in Italian.",
        ] {
            assert!(p.contains(want), "{want} in:\n{p}");
        }
        assert!(!p.contains("Task #") && !p.contains("task_get"));
    }

    #[tokio::test]
    async fn confirms_what_changes_what_runs() {
        let dir = std::env::temp_dir().join(format!("organizer-runner-confirm-{}", std::process::id()));
        let _ = fs::remove_dir_all(&dir);
        let asked = Arc::new(Mutex::new(vec![]));
        let answer = Arc::new(Mutex::new(true));
        let (a, b) = (asked.clone(), answer.clone());
        let confirm: Confirm = Arc::new(move |text: &str| {
            a.lock().unwrap().push(text.to_string());
            *b.lock().unwrap()
        });
        let vault = Arc::new(Memory::default());
        let r = Runner::new(
            Handle::current(),
            dir.join("agents.json"),
            "lab-pc".into(),
            "en",
            vault.clone(),
            Some(confirm),
        );
        r.set_path(OsString::new()); // no login shell asked in a unit test
        let server = "https://organizer.example.com/";
        let change = |c: Change| Change {
            id: 12,
            workspace: 1,
            username: "labbot".into(),
            ..c
        };
        // Settings while off: nothing asked.
        r.change(
            server,
            change(Change {
                model: Some("opus".into()),
                ..Default::default()
            }),
        )
        .unwrap();
        assert!(asked.lock().unwrap().is_empty());
        // Turned on: asked, with the command.
        r.change(
            server,
            change(Change {
                enabled: Some(true),
                token: Some("org_agent".into()),
                token_id: Some(5),
                ..Default::default()
            }),
        )
        .unwrap();
        assert_eq!(asked.lock().unwrap().len(), 1);
        assert!(asked.lock().unwrap()[0].contains("claude -p"));
        assert_eq!(vault.get(&account(server, "12")).unwrap().as_deref(), Some("org_agent"));
        // The model of a claude agent: not asked; its tools: asked; refused: nothing changes.
        r.change(
            server,
            change(Change {
                model: Some("sonnet".into()),
                ..Default::default()
            }),
        )
        .unwrap();
        assert_eq!(asked.lock().unwrap().len(), 1);
        *answer.lock().unwrap() = false;
        assert!(r
            .change(
                server,
                change(Change {
                    tools: Some(vec!["Bash".into()]),
                    ..Default::default()
                })
            )
            .is_err());
        assert_eq!(asked.lock().unwrap().len(), 2);
        let st = r.status(server);
        assert!(st.agents[0].conf.settings.tools.is_empty() && st.agents[0].conf.settings.model == "sonnet");
        // A custom command that is not closed is refused before asking.
        assert!(r
            .change(
                server,
                change(Change {
                    vendor: Some("custom".into()),
                    command: Some("x 'y".into()),
                    ..Default::default()
                })
            )
            .is_err());
        assert!(r
            .change(
                server,
                change(Change {
                    vendor: Some("other".into()),
                    ..Default::default()
                })
            )
            .is_err());
        // Turned off: the token leaves the keychain, its id comes back to be revoked.
        assert_eq!(
            r.change(
                server,
                change(Change {
                    enabled: Some(false),
                    ..Default::default()
                })
            )
            .unwrap(),
            Some(5)
        );
        assert_eq!(vault.get(&account(server, "12")).unwrap(), None);
        fs::remove_dir_all(&dir).unwrap();
    }

    #[test]
    #[cfg(unix)]
    fn removes_run_folders_left_behind() {
        let old = run_dir(-7).unwrap();
        write_private(&old.join("token"), "org_x").unwrap();
        let young = run_dir(-8).unwrap();
        let long_ago = SystemTime::now() - Duration::from_secs(3 * 3600);
        fs::File::open(&old)
            .unwrap()
            .set_times(fs::FileTimes::new().set_modified(long_ago))
            .unwrap();
        remove_stale_runs();
        assert!(!old.exists(), "an old one goes, its token with it");
        assert!(young.exists(), "a run in progress stays");
        fs::remove_dir_all(&young).unwrap();
    }

    #[test]
    fn writes_the_run_files_for_its_owner_only() {
        let dir = run_dir(424242).unwrap();
        let f = dir.join("token");
        write_private(&f, "org_x").unwrap();
        assert!(write_private(&f, "again").is_err(), "never over an existing file");
        #[cfg(unix)]
        {
            use std::os::unix::fs::PermissionsExt;
            assert_eq!(fs::metadata(&dir).unwrap().permissions().mode() & 0o777, 0o700);
            assert_eq!(fs::metadata(&f).unwrap().permissions().mode() & 0o777, 0o600);
        }
        fs::remove_dir_all(&dir).unwrap();
    }

    /// The real keychain of this computer (entries of a test service, removed at the end): only when asked,
    /// `cargo test --lib -- --ignored keychain`.
    #[test]
    #[ignore]
    fn keeps_the_agents_tokens_in_the_keychain() {
        let k = Keychain {
            service: "organizer-agent.test".into(),
        };
        let a = account("https://organizer.example.com/", "12");
        k.delete(&a).unwrap();
        assert_eq!(k.get(&a).unwrap(), None);
        k.set(&a, "org_not-a-real-token").unwrap();
        assert_eq!(k.get(&a).unwrap().as_deref(), Some("org_not-a-real-token"));
        k.delete(&a).unwrap();
        assert_eq!(k.get(&a).unwrap(), None);
    }
}
