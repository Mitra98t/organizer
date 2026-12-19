// The agents' runner end to end: runner.rs and agentcmd.rs against a real Organizer server, the Go one
// (go/bin/organizer: `make go-build`; ORGANIZER_SERVER_BIN for another one), with a temporary data folder on a free
// port. The page's part is done here by hand with the session, as native.js does it: the owner's token for the
// runner, the agent's named token. The agent's CLI is a fake one: a shell script named `claude` (or a custom
// command) that reads the token the way the real CLI would (the generated MCP configuration's headersHelper, or
// {token_file}), calls the Organizer MCP server with it (curl) and prints stream-json. The keychain is a stand-in
// (runner::Memory): the real one is tried by `cargo test --lib -- --ignored keychain`.
//
// `cargo test --test agents_e2e -- --ignored real_claude` runs the real Claude Code instead (it must be installed
// and signed in): one run of a test agent on the temporary server, with only the Organizer MCP tools.
// Without the server's executable the tests say so and pass.
#![cfg(unix)]

use organizer_app_lib::runner::{Change, Memory, Runner};
use reqwest::{header, Client, Method, StatusCode};
use serde_json::{json, Value};
use std::{
    fs,
    net::TcpListener,
    path::{Path, PathBuf},
    process::{Child, Command, Stdio},
    sync::Arc,
    time::{Duration, Instant},
};

const HOST: &str = "lab-pc";

fn root() -> PathBuf {
    Path::new(env!("CARGO_MANIFEST_DIR"))
        .join("../..")
        .canonicalize()
        .unwrap()
}

fn server_bin() -> Option<PathBuf> {
    let p = std::env::var_os("ORGANIZER_SERVER_BIN")
        .map(|p| root().join(p))
        .unwrap_or_else(|| root().join("go/bin/organizer"));
    p.is_file().then_some(p)
}

/// The server and its temporary folder, stopped and removed at the end (also when the test fails).
struct Server {
    child: Child,
    url: String,
    dir: PathBuf,
}

impl Drop for Server {
    fn drop(&mut self) {
        let _ = self.child.kill();
        let _ = self.child.wait();
        let _ = fs::remove_dir_all(&self.dir);
    }
}

/// The app's page: the session cookie.
struct Page {
    http: Client,
    url: String,
    cookie: String,
}

impl Page {
    async fn call(&self, method: Method, path: &str, body: Option<Value>) -> (StatusCode, Value) {
        let mut r = self
            .http
            .request(method, format!("{}/api{path}", self.url))
            .header("X-Requested-With", "organizer")
            .header(header::COOKIE, &self.cookie);
        if let Some(b) = body {
            r = r.header(header::CONTENT_TYPE, "application/json").body(b.to_string());
        }
        let res = r.send().await.unwrap();
        let status = res.status();
        let text = res.text().await.unwrap();
        (status, serde_json::from_str(&text).unwrap_or(Value::Null))
    }

    async fn ok(&self, method: Method, path: &str, body: Option<Value>) -> Value {
        let (s, v) = self.call(method.clone(), path, body).await;
        assert!(s.is_success(), "{method} {path}: {s} {v}");
        v
    }

    async fn task(&self, id: i64) -> Value {
        self.ok(Method::GET, &format!("/agent-tasks/{id}"), None).await
    }
}

async fn until<F: std::future::Future<Output = bool>>(what: &str, secs: u64, mut f: impl FnMut() -> F) {
    let end = Instant::now() + Duration::from_secs(secs);
    while Instant::now() < end {
        if f().await {
            return;
        }
        tokio::time::sleep(Duration::from_millis(100)).await;
    }
    panic!("timeout: {what}");
}

async fn start(dir: &Path) -> Option<Server> {
    let bin = server_bin()?;
    let port = TcpListener::bind("127.0.0.1:0").unwrap().local_addr().unwrap().port();
    let log = fs::File::create(dir.join("server.log")).unwrap();
    let child = Command::new(bin)
        .current_dir(root())
        .env("DATA_DIR", dir.join("data"))
        .env("PORT", port.to_string())
        .env("HOST", "127.0.0.1")
        // The page's session here has no device cookie (devices_e2e.rs is about those).
        .env("DEVICES", "off")
        .stdout(Stdio::null())
        .stderr(log)
        .spawn()
        .unwrap();
    let srv = Server {
        child,
        url: format!("http://127.0.0.1:{port}"),
        dir: dir.to_path_buf(),
    };
    let http = Client::new();
    until("the server up", 20, || async {
        http.get(format!("{}/healthz", srv.url))
            .send()
            .await
            .is_ok_and(|r| r.status().is_success())
    })
    .await;
    Some(srv)
}

/// A fresh server with its first account (anna) signed in, and an agent of hers: (server, page, agent id).
async fn world(name: &str) -> Option<(Server, Page, i64)> {
    let dir = std::env::temp_dir().join(format!("organizer-agents-{name}-{}", std::process::id()));
    let _ = fs::remove_dir_all(&dir);
    fs::create_dir_all(&dir).unwrap();
    let dir = dir.canonicalize().unwrap();
    let Some(srv) = start(&dir).await else {
        eprintln!("no server executable (make go-build, or ORGANIZER_SERVER_BIN): skipped");
        let _ = fs::remove_dir_all(&dir);
        return None;
    };
    let http = Client::new();
    let res = http
        .post(format!("{}/api/setup", srv.url))
        .header("X-Requested-With", "organizer")
        .header(header::CONTENT_TYPE, "application/json")
        .body(json!({ "username": "anna", "password": "test-password" }).to_string())
        .send()
        .await
        .unwrap();
    assert!(res.status().is_success());
    let cookie = res.headers()[header::SET_COOKIE]
        .to_str()
        .unwrap()
        .split(';')
        .next()
        .unwrap()
        .to_string();
    let page = Page {
        http,
        url: srv.url.clone(),
        cookie,
    };
    let a = page
        .ok(
            Method::POST,
            "/agents",
            Some(json!({ "username": "labbot", "name": "Lab bot", "vendor": "claude", "description": "helps in the lab" })),
        )
        .await;
    let id = a["agent"]["id"].as_i64().unwrap();
    Some((srv, page, id))
}

fn script(dir: &Path, name: &str, body: &str) {
    let p = dir.join(name);
    fs::write(&p, format!("#!/bin/sh\n{body}")).unwrap();
    use std::os::unix::fs::PermissionsExt;
    fs::set_permissions(&p, fs::Permissions::from_mode(0o755)).unwrap();
}

/// The fake `claude`: the prompt after -p, the MCP configuration after --mcp-config; the token from the
/// configuration's headersHelper, as Claude Code gets it. It comments on the task and ends the run itself
/// (task_run_end), printing what Claude Code would.
const FAKE_CLAUDE: &str = r#"
[ -n "$ORGANIZER_TOKEN" ] && { echo "the token is in the environment" >&2; exit 9; }
while [ $# -gt 0 ]; do
  case "$1" in
    -p) prompt="$2"; shift ;;
    --mcp-config) config="$2"; shift ;;
    --allowedTools) allowed="$2"; shift ;;
  esac
  shift
done
[ "$allowed" = "mcp__organizer" ] || { echo "allowed tools: $allowed" >&2; exit 8; }
url=$(sed 's/.*"url":"\([^"]*\)".*/\1/' "$config")
helper=$(sed 's/.*"headersHelper":"\([^"]*\)".*/\1/' "$config")
token=$(sh -c "$helper" | sed 's/.*"Bearer \([^"]*\)".*/\1/')
task=$(printf '%s\n' "$prompt" | sed -n 's/^Task #\([0-9]*\):.*/\1/p')
run=$(printf '%s\n' "$prompt" | sed -n 's/^This run (#\([0-9]*\)).*/\1/p')
echo "$$" > "$(dirname "$0")/pid"
call() {
  curl -s -X POST "$url" -H "Authorization: Bearer $token" -H 'Content-Type: application/json' \
    -H 'Accept: application/json, text/event-stream' -H 'MCP-Protocol-Version: 2026-07-28' \
    -H 'Mcp-Method: tools/call' -H "Mcp-Name: $1" \
    -d "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"tools/call\",\"params\":{\"name\":\"$1\",\"arguments\":$2,\"_meta\":{\"io.modelcontextprotocol/protocolVersion\":\"2026-07-28\",\"io.modelcontextprotocol/clientCapabilities\":{}}}}"
}
echo '{"type":"system","subtype":"init"}'
echo "{\"type\":\"assistant\",\"message\":{\"content\":[{\"type\":\"text\",\"text\":\"Saying hello on task $task.\"},{\"type\":\"tool_use\",\"name\":\"mcp__organizer__task_comment\",\"input\":{\"id\":$task,\"text\":\"hello from the fake agent\"}}]}}"
out=$(call task_comment "{\"id\":$task,\"text\":\"hello from the fake agent\"}")
case "$out" in *'"isError":true'*|'') echo "task_comment: $out" >&2; exit 7 ;; esac
call task_run_end "{\"run_id\":$run,\"status\":\"ok\",\"summary\":\"said hello\"}" > /dev/null
echo '{"type":"result","subtype":"success","is_error":false,"result":"Said hello."}'
"#;

#[tokio::test(flavor = "multi_thread", worker_threads = 4)]
async fn runs_agents_through_the_server() {
    let Some((srv, page, agent)) = world("run").await else {
        return;
    };
    let base = format!("{}/", srv.url);
    let bin = srv.dir.join("bin");
    fs::create_dir_all(&bin).unwrap();
    script(&bin, "claude", FAKE_CLAUDE);
    script(
        &bin,
        "failing-agent",
        "echo 'starting'\necho 'no model configured' >&2\nexit 3\n",
    );
    script(
        &bin,
        "sleepy-agent",
        "echo \"$$\" > \"$(dirname \"$0\")/sleepy.pid\"\necho 'thinking'\nsleep 60 &\nwait\n",
    );
    let work = srv.dir.join("work");
    fs::create_dir_all(&work).unwrap();

    // The runner, as the app makes it, with a quick look and one-second "minutes" for the timeout.
    let runner = Runner::build(
        tokio::runtime::Handle::current(),
        srv.dir.join("agents.json"),
        HOST.into(),
        "en",
        Arc::new(Memory::default()),
        None,
        Duration::from_millis(200),
        Duration::from_secs(1),
    );
    runner.set_path(std::env::join_paths([bin.clone(), "/usr/bin".into(), "/bin".into()]).unwrap());

    // "Run on this computer": the owner's token and the agent's named one, made with the session as native.js does.
    let t = page
        .ok(
            Method::POST,
            "/tokens",
            Some(json!({ "name": format!("Organizer app on {HOST} (agents)") })),
        )
        .await;
    {
        let (r, b, tok, id) = (
            runner.clone(),
            base.clone(),
            t["token"].as_str().unwrap().to_string(),
            t["id"].as_i64(),
        );
        tokio::task::spawn_blocking(move || r.enable(&b, "anna", tok, id).unwrap())
            .await
            .unwrap();
    }
    let named = page
        .ok(
            Method::POST,
            &format!("/agents/{agent}/tokens"),
            Some(json!({ "name": format!("Organizer app on {HOST}") })),
        )
        .await;
    let change = |c: Change| Change {
        id: agent,
        workspace: 1,
        username: "labbot".into(),
        name: "Lab bot".into(),
        ..c
    };
    let ch = change(Change {
        enabled: Some(true),
        vendor: Some("claude".into()),
        token: named["token"].as_str().map(String::from),
        token_id: named["id"].as_i64(),
        ..Default::default()
    });
    let r = runner.clone();
    let b = base.clone();
    tokio::task::spawn_blocking(move || r.change(&b, ch).unwrap())
        .await
        .unwrap();
    runner.add_folder(&base, agent, &work, false).unwrap();

    // A task marked to start by itself: the runner claims it, the fake claude comments with the agent's token and
    // ends the run itself; the runner's own end then gets 409, which is fine.
    let task = page
        .ok(
            Method::POST,
            "/agent-tasks",
            Some(json!({ "title": "Say hello", "agent_id": agent, "auto": true })),
        )
        .await["id"]
        .as_i64()
        .unwrap();
    until("the first run", 20, || async {
        let v = page.task(task).await;
        v["runs"][0]["status"] != "running" && v["runs"][0]["status"].is_string()
    })
    .await;
    let v = page.task(task).await;
    let run = &v["runs"][0];
    assert_eq!(run["status"], "ok", "{v}");
    assert_eq!(run["summary"], "said hello", "the agent's own summary: {run}");
    assert_eq!(run["runner"], HOST);
    assert_eq!(run["reason"], "auto");
    let comment = &v["comments"][0];
    assert_eq!(comment["text"], "hello from the fake agent");
    assert_eq!(
        comment["user_id"].as_i64(),
        Some(agent),
        "written as the agent, with its own token"
    );
    let steps = run["steps"].as_array().unwrap();
    assert!(
        steps
            .iter()
            .any(|s| s["kind"] == "run" && s["text"] == "task_comment: hello from the fake agent"),
        "the steps: {steps:?}"
    );
    assert!(steps
        .iter()
        .any(|s| s["kind"] == "say" && s["text"] == "Saying hello on task ".to_string() + &task.to_string() + "."));
    // The card: the run over, its steps; claude found in the given PATH; no run folder left (the token's file).
    until("the run in the card", 5, || {
        let r = runner.clone();
        let b = base.clone();
        async move { r.status(&b).runs.first().is_some_and(|x| x.status == "ok") }
    })
    .await;
    let st = runner.status(&base);
    assert!(st.enabled && st.error.is_none() && st.looked.is_some());
    let a = &st.agents[0];
    assert_eq!(a.installed.as_deref(), Some(bin.join("claude").to_str().unwrap()));
    assert!(a.has_token && a.running.is_none());
    assert_eq!(st.runs[0].summary, "Said hello.");
    let left: Vec<_> = fs::read_dir(std::env::temp_dir())
        .unwrap()
        .filter_map(|e| e.ok())
        .filter(|e| {
            e.file_name()
                .to_string_lossy()
                .starts_with(&format!("organizer-run-{}-", run["id"]))
        })
        .collect();
    assert!(left.is_empty(), "the run's folder is removed: {left:?}");
    assert!(
        !fs::read_to_string(srv.dir.join("agents.json"))
            .unwrap()
            .contains("org_"),
        "no token in agents.json"
    );

    // A custom command that fails: an error with what it said.
    let ch = change(Change {
        vendor: Some("custom".into()),
        command: Some("failing-agent {prompt}".into()),
        ..Default::default()
    });
    let (r, b) = (runner.clone(), base.clone());
    tokio::task::spawn_blocking(move || r.change(&b, ch).unwrap())
        .await
        .unwrap();
    page.ok(Method::POST, &format!("/agent-tasks/{task}/run"), None).await;
    runner.poke(&base);
    until("the failed run", 20, || async {
        let v = page.task(task).await;
        v["runs"].as_array().unwrap().len() == 2 && v["runs"][0]["status"] != "running"
    })
    .await;
    let run = page.task(task).await["runs"][0].clone();
    assert_eq!(run["status"], "error", "{run}");
    let summary = run["summary"].as_str().unwrap();
    assert!(
        summary.contains("exited") && summary.contains("no model configured"),
        "{summary}"
    );
    assert_eq!(run["reason"], "run_now");

    // Too long: stopped at its timeout (one "minute" here), what it started with it.
    let ch = change(Change {
        command: Some("sleepy-agent".into()),
        timeout: Some(1),
        ..Default::default()
    });
    let (r, b) = (runner.clone(), base.clone());
    tokio::task::spawn_blocking(move || r.change(&b, ch).unwrap())
        .await
        .unwrap();
    page.ok(Method::POST, &format!("/agent-tasks/{task}/run"), None).await;
    runner.poke(&base);
    until("the run timed out", 20, || async {
        let v = page.task(task).await;
        v["runs"].as_array().unwrap().len() == 3 && v["runs"][0]["status"] != "running"
    })
    .await;
    let run = page.task(task).await["runs"][0].clone();
    assert_eq!(run["status"], "error");
    assert!(
        run["summary"].as_str().unwrap().contains("timed out after 1 minutes"),
        "{run}"
    );
    let pid: i32 = fs::read_to_string(bin.join("sleepy.pid"))
        .unwrap()
        .trim()
        .parse()
        .unwrap();
    assert!(!alive(pid), "the command is stopped");

    // The app quits during a run: cancelled, and ended on the server.
    let ch = change(Change {
        timeout: Some(30),
        ..Default::default()
    });
    let (r, b) = (runner.clone(), base.clone());
    tokio::task::spawn_blocking(move || r.change(&b, ch).unwrap())
        .await
        .unwrap();
    fs::remove_file(bin.join("sleepy.pid")).unwrap();
    page.ok(Method::POST, &format!("/agent-tasks/{task}/run"), None).await;
    runner.poke(&base);
    until("running again", 20, || async { bin.join("sleepy.pid").exists() }).await;
    until("the run in the card", 5, || {
        let r = runner.clone();
        let b = base.clone();
        async move { r.status(&b).agents[0].running.as_ref().is_some_and(|x| x.run_id > 0) }
    })
    .await;
    runner.shutdown(Duration::from_secs(10)).await;
    let run = page.task(task).await["runs"][0].clone();
    assert_eq!(run["status"], "error");
    assert_eq!(
        run["summary"], "cancelled: the Organizer app was closed\n\nthinking",
        "{run}"
    );
    let pid: i32 = fs::read_to_string(bin.join("sleepy.pid"))
        .unwrap()
        .trim()
        .parse()
        .unwrap();
    assert!(!alive(pid), "the command is stopped");
}

fn alive(pid: i32) -> bool {
    Command::new("kill")
        .args(["-0", &pid.to_string()])
        .stderr(Stdio::null())
        .status()
        .is_ok_and(|s| s.success())
}

/// A token revoked in the app (Settings → Agents): the run says so instead of starting the CLI; turned off, the
/// runner gives back the tokens' ids to revoke.
#[tokio::test(flavor = "multi_thread", worker_threads = 4)]
async fn says_when_the_agents_token_no_longer_works() {
    let Some((srv, page, agent)) = world("revoked").await else {
        return;
    };
    let base = format!("{}/", srv.url);
    let bin = srv.dir.join("bin");
    fs::create_dir_all(&bin).unwrap();
    script(&bin, "claude", FAKE_CLAUDE);
    let runner = Runner::build(
        tokio::runtime::Handle::current(),
        srv.dir.join("agents.json"),
        HOST.into(),
        "en",
        Arc::new(Memory::default()),
        None,
        Duration::from_millis(200),
        Duration::from_secs(1),
    );
    runner.set_path(std::env::join_paths([bin.clone(), "/usr/bin".into(), "/bin".into()]).unwrap());
    let t = page
        .ok(
            Method::POST,
            "/tokens",
            Some(json!({ "name": "Organizer app on lab-pc (agents)" })),
        )
        .await;
    let named = page
        .ok(
            Method::POST,
            &format!("/agents/{agent}/tokens"),
            Some(json!({ "name": "Organizer app on lab-pc" })),
        )
        .await;
    let (r, b) = (runner.clone(), base.clone());
    let (tok, id) = (t["token"].as_str().unwrap().to_string(), t["id"].as_i64());
    let ch = Change {
        id: agent,
        workspace: 1,
        username: "labbot".into(),
        enabled: Some(true),
        token: named["token"].as_str().map(String::from),
        token_id: named["id"].as_i64(),
        ..Default::default()
    };
    tokio::task::spawn_blocking(move || {
        r.enable(&b, "anna", tok, id).unwrap();
        r.change(&b, ch).unwrap();
    })
    .await
    .unwrap();
    // Revoked from the app before the task.
    page.ok(Method::DELETE, &format!("/agents/{agent}/tokens/{}", named["id"]), None)
        .await;
    let task = page
        .ok(
            Method::POST,
            "/agent-tasks",
            Some(json!({ "title": "Say hello", "agent_id": agent, "auto": true })),
        )
        .await["id"]
        .as_i64()
        .unwrap();
    until("the run", 20, || async {
        let v = page.task(task).await;
        v["runs"][0]["status"].is_string() && v["runs"][0]["status"] != "running"
    })
    .await;
    let run = page.task(task).await["runs"][0].clone();
    assert_eq!(run["status"], "error");
    assert!(run["summary"].as_str().unwrap().contains("no longer works"), "{run}");
    assert!(!bin.join("pid").exists(), "the CLI did not start");
    assert!(runner.status(&base).agents[0]
        .problem
        .as_deref()
        .unwrap()
        .contains("no longer works"));
    // Turned off: the ids of the tokens to revoke.
    let r = runner.clone();
    let b = base.clone();
    let (person, agents) = tokio::task::spawn_blocking(move || r.disable(&b).unwrap())
        .await
        .unwrap();
    assert_eq!(person, t["id"].as_i64());
    assert_eq!(agents, [(agent, named["id"].as_i64().unwrap())]);
    assert!(!runner.status(&base).enabled);
}

/// The fake `claude` of answering: it reads what is new with the prompt's inbox cursors, answers anna in the chat and
/// ends the run itself.
const FAKE_ANSWER: &str = r#"
while [ $# -gt 0 ]; do
  case "$1" in
    -p) prompt="$2"; shift ;;
    --mcp-config) config="$2"; shift ;;
  esac
  shift
done
url=$(sed 's/.*"url":"\([^"]*\)".*/\1/' "$config")
helper=$(sed 's/.*"headersHelper":"\([^"]*\)".*/\1/' "$config")
token=$(sh -c "$helper" | sed 's/.*"Bearer \([^"]*\)".*/\1/')
run=$(printf '%s\n' "$prompt" | sed -n 's/^This run (#\([0-9]*\)).*/\1/p')
since=$(printf '%s\n' "$prompt" | sed -n 's/.*inbox {"since": "\([^"]*\)", "until": "\([^"]*\)"}.*/\1/p')
until=$(printf '%s\n' "$prompt" | sed -n 's/.*inbox {"since": "\([^"]*\)", "until": "\([^"]*\)"}.*/\2/p')
call() {
  curl -s -X POST "$url" -H "Authorization: Bearer $token" -H 'Content-Type: application/json' \
    -H 'Accept: application/json, text/event-stream' -H 'MCP-Protocol-Version: 2026-07-28' \
    -H 'Mcp-Method: tools/call' -H "Mcp-Name: $1" \
    -d "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"tools/call\",\"params\":{\"name\":\"$1\",\"arguments\":$2,\"_meta\":{\"io.modelcontextprotocol/protocolVersion\":\"2026-07-28\",\"io.modelcontextprotocol/clientCapabilities\":{}}}}"
}
echo '{"type":"system","subtype":"init"}'
in=$(call inbox "{\"since\":\"$since\",\"until\":\"$until\"}")
case "$in" in *'how many relays are left'*) ;; *) echo "inbox: $in" >&2; exit 7 ;; esac
echo '{"type":"assistant","message":{"content":[{"type":"tool_use","name":"mcp__organizer__message_send","input":{"to":"anna","text":"12 relays"}}]}}'
out=$(call message_send '{"to":"anna","text":"12 relays"}')
case "$out" in *'"isError":true'*|'') echo "message_send: $out" >&2; exit 6 ;; esac
call task_run_end "{\"run_id\":$run,\"status\":\"ok\",\"summary\":\"answered anna\"}" > /dev/null
echo '{"type":"result","subtype":"success","is_error":false,"result":"Answered anna."}'
"#;

/// A message to the agent starts it by itself within a look: it answers in the same chat; the run, without a task,
/// is in the card and among the agent's runs, and the message does not start it again.
#[tokio::test(flavor = "multi_thread", worker_threads = 4)]
async fn answers_a_message_by_itself() {
    let Some((srv, page, agent)) = world("answer").await else {
        return;
    };
    let base = format!("{}/", srv.url);
    let bin = srv.dir.join("bin");
    fs::create_dir_all(&bin).unwrap();
    script(&bin, "claude", FAKE_ANSWER);
    let runner = Runner::build(
        tokio::runtime::Handle::current(),
        srv.dir.join("agents.json"),
        HOST.into(),
        "en",
        Arc::new(Memory::default()),
        None,
        Duration::from_millis(200),
        Duration::from_secs(1),
    );
    runner.set_path(std::env::join_paths([bin.clone(), "/usr/bin".into(), "/bin".into()]).unwrap());
    let t = page
        .ok(
            Method::POST,
            "/tokens",
            Some(json!({ "name": "Organizer app on lab-pc (agents)" })),
        )
        .await;
    let named = page
        .ok(
            Method::POST,
            &format!("/agents/{agent}/tokens"),
            Some(json!({ "name": "Organizer app on lab-pc" })),
        )
        .await;
    let (r, b) = (runner.clone(), base.clone());
    let (tok, id) = (t["token"].as_str().unwrap().to_string(), t["id"].as_i64());
    let ch = Change {
        id: agent,
        workspace: 1,
        username: "labbot".into(),
        enabled: Some(true),
        vendor: Some("claude".into()),
        token: named["token"].as_str().map(String::from),
        token_id: named["id"].as_i64(),
        ..Default::default()
    };
    tokio::task::spawn_blocking(move || {
        r.enable(&b, "anna", tok, id).unwrap();
        r.change(&b, ch).unwrap();
    })
    .await
    .unwrap();

    // A few runs first, ended at once: the tests run side by side in one process, each server's runs from 1, and the
    // other test looks for its run's folder by its id.
    let task = page
        .ok(
            Method::POST,
            "/agent-tasks",
            Some(json!({ "title": "Count the relays", "agent_id": agent })),
        )
        .await["id"]
        .as_i64()
        .unwrap();
    for _ in 0..5 {
        let run = page
            .ok(
                Method::POST,
                "/agents/runner/claim",
                Some(json!({ "task_id": task, "runner": "elsewhere" })),
            )
            .await;
        page.ok(
            Method::POST,
            "/agents/runner/end",
            Some(json!({ "run_id": run["run_id"], "status": "skipped" })),
        )
        .await;
    }

    // anna writes to her agent in a private chat.
    let dm = page
        .ok(Method::POST, "/chat/direct", Some(json!({ "user_id": agent })))
        .await["id"]
        .as_i64()
        .unwrap();
    page.ok(
        Method::POST,
        "/chat",
        Some(json!({ "channel": dm, "text": "how many relays are left?" })),
    )
    .await;
    until("the answer in the chat", 20, || async {
        let v = page.ok(Method::GET, &format!("/chat?channel={dm}"), None).await;
        v.to_string().contains("12 relays")
    })
    .await;
    until("the run over", 10, || async {
        let v = page.ok(Method::GET, &format!("/agents/{agent}/runs"), None).await;
        v[0]["status"].is_string() && v[0]["status"] != "running"
    })
    .await;
    let runs = page.ok(Method::GET, &format!("/agents/{agent}/runs"), None).await;
    let run = &runs[0];
    assert_eq!(run["status"], "ok", "{runs}");
    assert_eq!(run["reason"], "messages");
    assert!(run["task_id"].is_null());
    assert_eq!(run["summary"], "answered anna");
    assert_eq!(run["runner"], HOST);
    assert!(
        run["steps"]
            .as_array()
            .unwrap()
            .iter()
            .any(|s| s["text"] == "message_send: 12 relays"),
        "{run}"
    );
    until("the run in the card", 5, || {
        let r = runner.clone();
        let b = base.clone();
        async move { r.status(&b).runs.first().is_some_and(|x| x.status == "ok") }
    })
    .await;
    let st = runner.status(&base);
    assert_eq!(st.runs[0].reason, "messages");
    assert_eq!(st.runs[0].task_id, 0);
    // Handled: a few looks later still one run.
    tokio::time::sleep(Duration::from_millis(1000)).await;
    let runs = page.ok(Method::GET, &format!("/agents/{agent}/runs"), None).await;
    let answering = runs
        .as_array()
        .unwrap()
        .iter()
        .filter(|r| r["reason"] == "messages")
        .count();
    assert_eq!(answering, 1, "{runs}");
    runner.shutdown(Duration::from_secs(5)).await;
}

/// The real Claude Code, in the login shell's PATH, signed in: one run of a test agent of a temporary server, with
/// only the Organizer MCP tools. Asked for explicitly: it costs a little of the account's usage.
#[tokio::test(flavor = "multi_thread", worker_threads = 4)]
#[ignore]
async fn real_claude() {
    let Some((srv, page, agent)) = world("claude").await else {
        return;
    };
    let base = format!("{}/", srv.url);
    let runner = Runner::build(
        tokio::runtime::Handle::current(),
        srv.dir.join("agents.json"),
        HOST.into(),
        "en",
        Arc::new(Memory::default()),
        None,
        Duration::from_millis(500),
        Duration::from_secs(60),
    );
    let t = page
        .ok(
            Method::POST,
            "/tokens",
            Some(json!({ "name": "Organizer app on lab-pc (agents)" })),
        )
        .await;
    let named = page
        .ok(
            Method::POST,
            &format!("/agents/{agent}/tokens"),
            Some(json!({ "name": "Organizer app on lab-pc" })),
        )
        .await;
    let work = srv.dir.join("work");
    fs::create_dir_all(&work).unwrap();
    let (r, b) = (runner.clone(), base.clone());
    let (tok, id) = (t["token"].as_str().unwrap().to_string(), t["id"].as_i64());
    let ch = Change {
        id: agent,
        workspace: 1,
        username: "labbot".into(),
        name: "Lab bot".into(),
        enabled: Some(true),
        vendor: Some("claude".into()),
        model: std::env::var("ORGANIZER_TEST_MODEL").ok(),
        timeout: Some(5),
        token: named["token"].as_str().map(String::from),
        token_id: named["id"].as_i64(),
        ..Default::default()
    };
    let w = work.clone();
    tokio::task::spawn_blocking(move || {
        r.enable(&b, "anna", tok, id).unwrap();
        r.change(&b, ch).unwrap();
        r.add_folder(&b, agent, &w, false).unwrap();
        let st = r.status(&b);
        assert!(st.agents[0].installed.is_some(), "claude is not installed here");
        eprintln!("command: {}", st.agents[0].preview);
    })
    .await
    .unwrap();
    let task = page
        .ok(
            Method::POST,
            "/agent-tasks",
            Some(
                json!({ "title": "Comment 'hello' on this task", "agent_id": agent, "auto": true,
                "description": "Write one comment on this task with the text hello, then end the run." }),
            ),
        )
        .await["id"]
        .as_i64()
        .unwrap();
    until("the real run", 300, || async {
        let v = page.task(task).await;
        v["runs"][0]["status"].is_string() && v["runs"][0]["status"] != "running"
    })
    .await;
    // The agent may end the run itself before its CLI exits: the runner's own end (and the run folder's removal)
    // comes after.
    until("the runner done", 60, || {
        let r = runner.clone();
        let b = base.clone();
        async move { r.status(&b).agents[0].running.is_none() }
    })
    .await;
    let v = page.task(task).await;
    eprintln!("run: {}", serde_json::to_string_pretty(&v["runs"][0]).unwrap());
    eprintln!("comments: {}", v["comments"]);
    for r in runner.status(&base).runs {
        eprintln!("card: {} {}", r.status, r.summary);
    }
    assert_eq!(v["runs"][0]["status"], "ok", "{v}");
    let comments = v["comments"].as_array().unwrap();
    assert!(
        comments
            .iter()
            .any(|c| c["user_id"].as_i64() == Some(agent)
                && c["text"].as_str().unwrap().to_lowercase().contains("hello")),
        "{comments:?}"
    );
}
