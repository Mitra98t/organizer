// How an agent is started on this computer (runner.rs runs it): the command line per vendor, the files it gets (the
// MCP configuration, the token), where the program is (the login shell's PATH: an app started from the Dock or the
// Start menu does not inherit the one the terminal has), and what its output says (the steps the app shows turning
// around the agent, and its summary at the end). No I/O here besides the PATH lookup: the rest is tested as is.
//
// The token never goes in the prompt, in argv (visible to every process of the computer) nor, where the CLI allows
// it, in the environment (which every tool the model runs would inherit): it is written to a 0600 file in a 0700
// folder of the run, removed at its end, and the generated MCP configuration points there.
//   - claude: the MCP configuration's `headersHelper` prints the Authorization header from that file (Claude Code
//     runs it when it connects); the configuration itself holds no secret. The model gets only the Organizer MCP
//     tools unless the owner allows more (--tools "" and --allowedTools mcp__organizer).
//   - qwen, gemini: their system settings file (GEMINI_CLI_SYSTEM_SETTINGS_PATH / QWEN_CODE_SYSTEM_SETTINGS_PATH,
//     0600 in the run's folder) holds the server with its header; the server is trusted (its tools run without a
//     confirmation nobody could give) and the only one allowed.
//   - codex: it reads a bearer token only from an environment variable (bearer_token_env_var), so the token is in
//     ORGANIZER_TOKEN for the codex process; its shell tool does not get it: Codex's shell_environment_policy leaves
//     out variables whose name has TOKEN, and the generated command excludes ORGANIZER_TOKEN by name as well.
//   - custom: any command, with {prompt}, {mcp_config} (a JSON file in the Claude Code format, with the header),
//     {token_file} (the token alone), {mcp_url}, {model}, {effort}, {folder} replaced inside its arguments (no shell:
//     a placeholder is never split nor interpreted).
use serde::{Deserialize, Serialize};
use serde_json::{json, Value};
use std::{
    ffi::OsString,
    path::{Path, PathBuf},
    time::Duration,
};

/// The MCP server's name in the generated configurations (the model sees its tools as mcp__organizer__…).
pub const SERVER: &str = "organizer";
/// The environment variable of codex's token.
pub const TOKEN_VAR: &str = "ORGANIZER_TOKEN";
/// The vendors with a ready command; anything else is "custom".
pub const VENDORS: &[&str] = &["claude", "codex", "qwen", "gemini", "custom"];

/// What the owner sets for an agent on this computer (runner.rs keeps it in agents.json).
#[derive(Serialize, Deserialize, Clone, Debug, Default, PartialEq)]
#[serde(default)]
pub struct Settings {
    pub vendor: String,
    /// The template of a custom command (vendor "custom").
    pub command: String,
    pub model: String,
    pub effort: String,
    /// More than the Organizer MCP tools: Claude Code's tool rules ("Read", "Bash(git *)"), Gemini's and Qwen's tool
    /// names; for codex "workspace-write" or "danger-full-access" (the sandbox) and "network".
    pub tools: Vec<String>,
    /// The working folder (the home folder when empty) and the others it may use.
    pub folder: String,
    pub extra_folders: Vec<String>,
    /// Instructions added to every run's prompt (the 0.34 bot's own, when imported).
    pub instructions: String,
}

/// The run's own files and values (runner.rs makes the folder and writes the files).
pub struct Run<'a> {
    pub prompt: &'a str,
    pub mcp_url: &'a str,
    pub dir: &'a Path, // the run's private folder (0700)
}

impl Run<'_> {
    pub fn token_file(&self) -> PathBuf {
        self.dir.join("token")
    }
    pub fn headers_file(&self) -> PathBuf {
        self.dir.join("headers.json")
    }
    pub fn mcp_config(&self) -> PathBuf {
        self.dir.join("mcp.json")
    }
    pub fn settings_file(&self) -> PathBuf {
        self.dir.join("settings.json")
    }
}

/// A command ready to start: the files to write first (path, content; all 0600), the program, its arguments, its
/// working folder and its environment's additions. token_env: the variable that gets the token (codex only).
#[derive(Debug)]
pub struct Command {
    pub program: String,
    pub args: Vec<String>,
    pub cwd: PathBuf,
    pub env: Vec<(String, String)>,
    pub token_env: Option<&'static str>,
    pub files: Vec<(PathBuf, String)>,
}

pub fn home() -> PathBuf {
    #[allow(deprecated)]
    std::env::home_dir().unwrap_or_else(|| PathBuf::from("/"))
}

fn working_folder(s: &Settings) -> PathBuf {
    if s.folder.trim().is_empty() {
        home()
    } else {
        PathBuf::from(&s.folder)
    }
}

/// The vendor's command as the card shows it (the prompt and the files as <placeholders>): the owner sees what runs.
pub fn preview(s: &Settings) -> String {
    let dir = PathBuf::from("<run>");
    let run = Run {
        prompt: "<prompt>",
        mcp_url: "<server>/mcp",
        dir: &dir,
    };
    match build(s, &run, "<token>") {
        Ok(c) => std::iter::once(c.program)
            .chain(c.args)
            .map(|a| quote(&a))
            .collect::<Vec<_>>()
            .join(" "),
        Err(e) => e,
    }
}

/// An argument as a shell would need it, for showing only (nothing here goes through a shell).
fn quote(a: &str) -> String {
    if !a.is_empty()
        && a.chars()
            .all(|c| c.is_ascii_alphanumeric() || "-_./:=,@%+<>{}*".contains(c))
    {
        a.to_string()
    } else {
        format!("'{}'", a.replace('\'', "'\\''"))
    }
}

/// Claude Code's built-in tools named by the owner's rules ("Bash(git *)" → Bash): the others are left out.
fn builtin_tools(rules: &[String]) -> Vec<String> {
    let mut out: Vec<String> = vec![];
    for r in rules {
        let name = r.split('(').next().unwrap_or("").trim();
        if !name.is_empty() && !name.starts_with("mcp__") && !out.iter().any(|x| x == name) {
            out.push(name.to_string());
        }
    }
    out
}

fn clean(list: &[String]) -> Vec<String> {
    list.iter()
        .map(|s| s.trim().to_string())
        .filter(|s| !s.is_empty())
        .collect()
}

/// The command of an agent for one run. token: written to the run's files (or, for codex, its environment).
pub fn build(s: &Settings, run: &Run, token: &str) -> Result<Command, String> {
    let cwd = working_folder(s);
    let extra = clean(&s.extra_folders);
    let tools = clean(&s.tools);
    let model = s.model.trim();
    let effort = s.effort.trim();
    let header = json!({ "Authorization": format!("Bearer {token}") }).to_string();
    let mut files = vec![(run.token_file(), token.to_string())];
    let mut env = vec![];
    let mut token_env = None;
    let vendor = s.vendor.as_str();
    let (program, args) = match vendor {
        "claude" => {
            files.push((run.headers_file(), header.clone()));
            let helper = if cfg!(windows) {
                format!("type \"{}\"", run.headers_file().display())
            } else {
                format!("cat '{}'", run.headers_file().display())
            };
            let config = json!({ "mcpServers": { SERVER: {
                "type": "http", "url": run.mcp_url, "headersHelper": helper } } });
            files.push((run.mcp_config(), config.to_string()));
            let mut allowed = vec![format!("mcp__{SERVER}")];
            allowed.extend(tools.iter().cloned());
            let mut a: Vec<String> = vec![
                "-p".into(),
                run.prompt.into(),
                "--mcp-config".into(),
                run.mcp_config().display().to_string(),
                "--strict-mcp-config".into(),
                // Only the built-in tools the owner allowed ("" = none): the Organizer MCP tools are always there.
                "--tools".into(),
                builtin_tools(&tools).join(","),
                "--allowedTools".into(),
                allowed.join(","),
                // Nobody is there to answer a permission prompt: what is not allowed above is refused.
                "--permission-mode".into(),
                "dontAsk".into(),
                "--output-format".into(),
                "stream-json".into(),
                "--verbose".into(),
                "--no-session-persistence".into(),
            ];
            if !model.is_empty() {
                a.extend(["--model".into(), model.into()]);
            }
            if !effort.is_empty() {
                a.extend(["--effort".into(), effort.into()]);
            }
            for d in &extra {
                a.extend(["--add-dir".into(), d.clone()]);
            }
            ("claude".to_string(), a)
        }
        "codex" => {
            token_env = Some(TOKEN_VAR);
            let sandbox = ["danger-full-access", "workspace-write"]
                .into_iter()
                .find(|m| tools.iter().any(|t| t == m))
                .unwrap_or("read-only");
            let mut a: Vec<String> = vec![
                "exec".into(),
                "--json".into(),
                "--skip-git-repo-check".into(),
                "--ephemeral".into(),
                "--sandbox".into(),
                sandbox.into(),
                "-C".into(),
                cwd.display().to_string(),
                "-c".into(),
                "approval_policy=\"never\"".into(),
                "-c".into(),
                format!("mcp_servers.{SERVER}.url={}", toml_str(run.mcp_url)),
                "-c".into(),
                format!("mcp_servers.{SERVER}.bearer_token_env_var={}", toml_str(TOKEN_VAR)),
                "-c".into(),
                format!("shell_environment_policy.exclude=[{}]", toml_str(TOKEN_VAR)),
            ];
            if tools.iter().any(|t| t == "network") {
                a.extend(["-c".into(), "sandbox_workspace_write.network_access=true".into()]);
            }
            if !model.is_empty() {
                a.extend(["-m".into(), model.into()]);
            }
            if !effort.is_empty() {
                a.extend(["-c".into(), format!("model_reasoning_effort={}", toml_str(effort))]);
            }
            for d in &extra {
                a.extend(["--add-dir".into(), d.clone()]);
            }
            a.push(run.prompt.into());
            ("codex".to_string(), a)
        }
        "qwen" | "gemini" => {
            let settings = json!({ "mcpServers": { SERVER: {
                "httpUrl": run.mcp_url, "headers": { "Authorization": format!("Bearer {token}") }, "trust": true } } });
            files.push((run.settings_file(), settings.to_string()));
            let var = if vendor == "qwen" {
                "QWEN_CODE_SYSTEM_SETTINGS_PATH"
            } else {
                "GEMINI_CLI_SYSTEM_SETTINGS_PATH"
            };
            env.push((var.to_string(), run.settings_file().display().to_string()));
            let mut a: Vec<String> = vec![
                "-p".into(),
                run.prompt.into(),
                "--output-format".into(),
                "stream-json".into(),
                "--allowed-mcp-server-names".into(),
                SERVER.into(),
            ];
            if !tools.is_empty() {
                a.extend(["--allowed-tools".into(), tools.join(",")]);
            }
            if !model.is_empty() {
                a.extend(["-m".into(), model.into()]);
            }
            if !extra.is_empty() {
                a.extend(["--include-directories".into(), extra.join(",")]);
            }
            (vendor.to_string(), a)
        }
        "custom" => {
            let config = json!({ "mcpServers": { SERVER: {
                "type": "http", "url": run.mcp_url, "headers": { "Authorization": format!("Bearer {token}") } } } });
            files.push((run.mcp_config(), config.to_string()));
            let words = split(&s.command)?;
            if words.is_empty() {
                return Err("The command is empty".into());
            }
            let folder = cwd.display().to_string();
            let fill = |w: &str| {
                w.replace("{prompt}", run.prompt)
                    .replace("{mcp_config}", &run.mcp_config().display().to_string())
                    .replace("{token_file}", &run.token_file().display().to_string())
                    .replace("{mcp_url}", run.mcp_url)
                    .replace("{model}", model)
                    .replace("{effort}", effort)
                    .replace("{folder}", &folder)
            };
            let mut it = words.iter().map(|w| fill(w));
            (it.next().unwrap(), it.collect())
        }
        other => {
            return Err(format!(
                "Unknown vendor \"{other}\": claude, codex, qwen, gemini or custom"
            ))
        }
    };
    Ok(Command {
        program,
        args,
        cwd,
        env,
        token_env,
        files,
    })
}

/// A TOML string for codex's -c (its value is parsed as TOML).
fn toml_str(s: &str) -> String {
    serde_json::to_string(s).unwrap() // a JSON string is a valid TOML basic string
}

/// A command template split into words like a shell would, without expanding anything: spaces separate, '…' and
/// "…" group (\" and \\ inside double quotes), \ outside quotes keeps the next character.
pub fn split(s: &str) -> Result<Vec<String>, String> {
    let mut out = vec![];
    let mut cur = String::new();
    let mut has = false;
    let mut chars = s.chars();
    while let Some(c) = chars.next() {
        match c {
            '\'' => {
                has = true;
                loop {
                    match chars.next() {
                        Some('\'') => break,
                        Some(x) => cur.push(x),
                        None => return Err("A ' is not closed".into()),
                    }
                }
            }
            '"' => {
                has = true;
                loop {
                    match chars.next() {
                        Some('"') => break,
                        Some('\\') => match chars.next() {
                            Some(x @ ('"' | '\\')) => cur.push(x),
                            Some(x) => {
                                cur.push('\\');
                                cur.push(x);
                            }
                            None => return Err("A \" is not closed".into()),
                        },
                        Some(x) => cur.push(x),
                        None => return Err("A \" is not closed".into()),
                    }
                }
            }
            '\\' => {
                has = true;
                if let Some(x) = chars.next() {
                    cur.push(x);
                }
            }
            c if c.is_whitespace() => {
                if has {
                    out.push(std::mem::take(&mut cur));
                    has = false;
                }
            }
            c => {
                has = true;
                cur.push(c);
            }
        }
    }
    if has {
        out.push(cur);
    }
    Ok(out)
}

// ---------- where the programs are ----------

/// The PATH the person's terminal has: on macOS an app started from the Dock gets only /usr/bin:/bin:/usr/sbin:/sbin,
/// so claude (Homebrew, npm, ~/.local/bin) would not be found. Asked once to the login shell (interactive, so that
/// what .zshrc adds is there too), with a time limit; the places those CLIs install to are added in any case.
pub fn login_path() -> OsString {
    let mut dirs: Vec<PathBuf> = vec![];
    #[cfg(unix)]
    if let Some(p) = shell_path() {
        dirs.extend(std::env::split_paths(&p));
    }
    if let Some(p) = std::env::var_os("PATH") {
        dirs.extend(std::env::split_paths(&p));
    }
    let h = home();
    for d in [
        ".local/bin",
        ".claude/local",
        ".npm-global/bin",
        ".bun/bin",
        ".cargo/bin",
        ".volta/bin",
        "bin",
    ] {
        dirs.push(h.join(d));
    }
    #[cfg(unix)]
    for d in ["/opt/homebrew/bin", "/usr/local/bin", "/usr/bin", "/bin"] {
        dirs.push(PathBuf::from(d));
    }
    let mut seen = std::collections::HashSet::new();
    dirs.retain(|d| !d.as_os_str().is_empty() && seen.insert(d.clone()));
    std::env::join_paths(dirs).unwrap_or_default()
}

#[cfg(unix)]
const MARK: &str = "__ORGANIZER_PATH__";

/// The login shell's PATH (None when it does not answer in 5 s or says nothing usable).
#[cfg(unix)]
fn shell_path() -> Option<String> {
    let shell = std::env::var("SHELL")
        .ok()
        .filter(|s| !s.is_empty())
        .unwrap_or_else(|| {
            if cfg!(target_os = "macos") {
                "/bin/zsh"
            } else {
                "/bin/sh"
            }
            .into()
        });
    let fish = shell.ends_with("/fish");
    let script = if fish {
        format!("echo {MARK}(string join : $PATH){MARK}")
    } else {
        format!("printf '%s' \"{MARK}$PATH{MARK}\"")
    };
    // Interactive first (nvm, asdf and the like are set up in .zshrc / .bashrc), then only login.
    for flags in [&["-i", "-l", "-c"][..], &["-l", "-c"][..]] {
        if let Some(out) = run_for(&shell, flags, &script, Duration::from_secs(5)) {
            if let Some(p) = between(&out, MARK) {
                if !p.is_empty() {
                    return Some(p);
                }
            }
        }
    }
    None
}

#[cfg(unix)]
fn between(text: &str, mark: &str) -> Option<String> {
    let a = text.find(mark)? + mark.len();
    let b = text[a..].find(mark)? + a;
    Some(text[a..b].trim().to_string())
}

/// A program's output, or None if it fails or takes longer than limit (then it is killed).
#[cfg(unix)]
fn run_for(program: &str, flags: &[&str], script: &str, limit: Duration) -> Option<String> {
    use std::{io::Read, process::Stdio};
    let mut child = std::process::Command::new(program)
        .args(flags)
        .arg(script)
        .stdin(Stdio::null())
        .stdout(Stdio::piped())
        .stderr(Stdio::null())
        .spawn()
        .ok()?;
    let end = std::time::Instant::now() + limit;
    loop {
        match child.try_wait() {
            Ok(Some(_)) => break,
            Ok(None) if std::time::Instant::now() < end => std::thread::sleep(Duration::from_millis(20)),
            _ => {
                let _ = child.kill();
                let _ = child.wait();
                return None;
            }
        }
    }
    let mut out = String::new();
    child.stdout.take()?.read_to_string(&mut out).ok()?;
    Some(out)
}

/// Where a program is: a path as it is (when it exists), otherwise the first directory of path that has it (with
/// the extensions of PATHEXT on Windows).
pub fn find_program(program: &str, path: &std::ffi::OsStr) -> Option<PathBuf> {
    if program.is_empty() {
        return None;
    }
    let p = Path::new(program);
    if p.components().count() > 1 {
        return runnable(p).then(|| p.to_path_buf());
    }
    let exts: Vec<String> = if cfg!(windows) {
        std::env::var("PATHEXT")
            .unwrap_or_else(|_| ".COM;.EXE;.BAT;.CMD".into())
            .split(';')
            .map(|e| e.to_lowercase())
            .chain(std::iter::once(String::new()))
            .collect()
    } else {
        vec![String::new()]
    };
    for dir in std::env::split_paths(path) {
        for e in &exts {
            let candidate = dir.join(format!("{program}{e}"));
            if runnable(&candidate) {
                return Some(candidate);
            }
        }
    }
    None
}

fn runnable(p: &Path) -> bool {
    let Ok(m) = std::fs::metadata(p) else { return false };
    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt;
        m.is_file() && m.permissions().mode() & 0o111 != 0
    }
    #[cfg(not(unix))]
    m.is_file()
}

// ---------- what the agent says while it works ----------

/// A step of a run, as the server keeps it (kind: run = a tool it uses, say = what it writes, error).
#[derive(Serialize, Clone, Debug, PartialEq)]
pub struct Step {
    pub kind: &'static str,
    pub text: String,
}

/// Reads the CLI's output line by line: claude's and qwen's stream-json, codex's --json events, gemini's
/// stream-json; any other line is what the program says. The summary is the last thing the agent wrote (claude's
/// result), and whether the CLI itself said it failed.
#[derive(Default)]
pub struct Output {
    pub summary: String,
    pub failed: Option<String>,
    pending: String, // gemini's message in pieces (delta), until the next event
}

const STEP_MAX: usize = 400;

fn cut(s: &str, n: usize) -> String {
    let s = s.trim();
    if s.chars().count() <= n {
        return s.to_string();
    }
    let mut out: String = s.chars().take(n.saturating_sub(1)).collect();
    out.push('…');
    out
}

/// A tool call as a step: its name (without the MCP prefix) and what it acts on.
fn tool_step(name: &str, input: &Value) -> Step {
    let name = name
        .strip_prefix(&format!("mcp__{SERVER}__"))
        .unwrap_or(name)
        .to_string();
    let detail = [
        "command",
        "file_path",
        "path",
        "pattern",
        "url",
        "query",
        "q",
        "text",
        "title",
    ]
    .iter()
    .find_map(|k| input.get(*k).and_then(Value::as_str).map(String::from))
    .or_else(|| input.as_object().filter(|o| !o.is_empty()).map(|_| input.to_string()));
    Step {
        kind: "run",
        text: cut(
            &match detail {
                Some(d) => format!("{name}: {d}"),
                None => name,
            },
            STEP_MAX,
        ),
    }
}

fn say(text: &str) -> Option<Step> {
    let t = cut(text, STEP_MAX);
    (!t.is_empty()).then_some(Step { kind: "say", text: t })
}

fn error(text: &str) -> Step {
    Step {
        kind: "error",
        text: cut(text, STEP_MAX),
    }
}

/// The text of a tool result (a string or a list of {type: text, text}).
fn result_text(v: &Value) -> String {
    match v {
        Value::String(s) => s.clone(),
        Value::Array(a) => a
            .iter()
            .filter_map(|x| x.get("text").and_then(Value::as_str))
            .collect::<Vec<_>>()
            .join(" "),
        _ => String::new(),
    }
}

impl Output {
    /// The steps of one line of output.
    pub fn line(&mut self, line: &str) -> Vec<Step> {
        let line = line.trim();
        if line.is_empty() {
            return vec![];
        }
        let Ok(v) = serde_json::from_str::<Value>(line) else {
            // Plain text (a custom command): what it says, and its last line is its summary.
            self.summary = line.to_string();
            return self.flush().into_iter().chain(say(line)).collect();
        };
        let kind = v.get("type").and_then(Value::as_str).unwrap_or("");
        let mut out = vec![];
        if !(kind == "message" && v.get("delta").and_then(Value::as_bool) == Some(true)) {
            out.extend(self.flush());
        }
        match kind {
            // claude, qwen: {type: assistant|user, message: {content: [...]}}, {type: result, result, is_error}
            "assistant" | "user" => {
                for c in v
                    .pointer("/message/content")
                    .and_then(Value::as_array)
                    .into_iter()
                    .flatten()
                {
                    match c.get("type").and_then(Value::as_str) {
                        Some("text") => {
                            let t = c.get("text").and_then(Value::as_str).unwrap_or("");
                            if !t.trim().is_empty() {
                                self.summary = t.trim().to_string();
                            }
                            out.extend(say(t));
                        }
                        Some("tool_use") => out.push(tool_step(
                            c.get("name").and_then(Value::as_str).unwrap_or("tool"),
                            c.get("input").unwrap_or(&Value::Null),
                        )),
                        Some("tool_result") if c.get("is_error").and_then(Value::as_bool) == Some(true) => {
                            out.push(error(&result_text(c.get("content").unwrap_or(&Value::Null))))
                        }
                        _ => {}
                    }
                }
            }
            "result" => {
                // claude/qwen: {result, is_error, subtype}; gemini: {status: success|error, error: {message}}
                if let Some(r) = v.get("result").and_then(Value::as_str) {
                    if !r.trim().is_empty() {
                        self.summary = r.trim().to_string();
                    }
                }
                let failed = v.get("is_error").and_then(Value::as_bool) == Some(true)
                    || v.get("status").and_then(Value::as_str) == Some("error");
                if failed {
                    let why = v
                        .pointer("/error/message")
                        .and_then(Value::as_str)
                        .or_else(|| v.get("result").and_then(Value::as_str))
                        .or_else(|| v.get("subtype").and_then(Value::as_str))
                        .unwrap_or("the agent stopped with an error")
                        .to_string();
                    out.push(error(&why));
                    self.failed = Some(why);
                }
            }
            // codex: {type: item.started|item.completed, item: {type, …}}, turn.failed, error
            "item.started" | "item.completed" => {
                let item = v.get("item").unwrap_or(&Value::Null);
                let done = kind == "item.completed";
                match item.get("type").and_then(Value::as_str) {
                    Some("agent_message") if done => {
                        let t = item.get("text").and_then(Value::as_str).unwrap_or("");
                        if !t.trim().is_empty() {
                            self.summary = t.trim().to_string();
                        }
                        out.extend(say(t));
                    }
                    Some("command_execution") if !done => out.push(tool_step(
                        "shell",
                        &json!({ "command": item.get("command").cloned().unwrap_or(Value::Null) }),
                    )),
                    Some("mcp_tool_call") if !done => out.push(tool_step(
                        item.get("tool").and_then(Value::as_str).unwrap_or("tool"),
                        item.get("arguments").unwrap_or(&Value::Null),
                    )),
                    Some("mcp_tool_call") if item.get("status").and_then(Value::as_str) == Some("failed") => {
                        out.push(error(&format!(
                            "{}: {}",
                            item.get("tool").and_then(Value::as_str).unwrap_or("tool"),
                            item.pointer("/error/message")
                                .and_then(Value::as_str)
                                .unwrap_or("failed")
                        )))
                    }
                    Some("file_change") if done => out.push(Step {
                        kind: "run",
                        text: cut(
                            &format!(
                                "files: {}",
                                item.get("changes")
                                    .and_then(Value::as_array)
                                    .map(|c| c
                                        .iter()
                                        .filter_map(|x| x.get("path").and_then(Value::as_str))
                                        .collect::<Vec<_>>()
                                        .join(", "))
                                    .unwrap_or_default()
                            ),
                            STEP_MAX,
                        ),
                    }),
                    Some("error") => out.push(error(item.get("message").and_then(Value::as_str).unwrap_or("error"))),
                    _ => {}
                }
            }
            "turn.failed" | "error" => {
                let why = v
                    .pointer("/error/message")
                    .or_else(|| v.get("message"))
                    .and_then(Value::as_str)
                    .unwrap_or("the agent stopped with an error")
                    .to_string();
                out.push(error(&why));
                self.failed = Some(why);
            }
            // gemini: {type: message, role, content, delta}, {type: tool_use, tool_name, parameters}, tool_result
            "message" => {
                if v.get("role").and_then(Value::as_str) == Some("assistant") {
                    let t = v.get("content").and_then(Value::as_str).unwrap_or("");
                    if v.get("delta").and_then(Value::as_bool) == Some(true) {
                        self.pending.push_str(t);
                    } else {
                        self.pending = t.to_string();
                        out.extend(self.flush());
                    }
                }
            }
            "tool_use" => out.push(tool_step(
                v.get("tool_name").and_then(Value::as_str).unwrap_or("tool"),
                v.get("parameters").unwrap_or(&Value::Null),
            )),
            "tool_result" if v.get("status").and_then(Value::as_str) == Some("error") => out.push(error(
                v.pointer("/error/message")
                    .and_then(Value::as_str)
                    .or_else(|| v.get("output").and_then(Value::as_str))
                    .unwrap_or("tool failed"),
            )),
            _ => {}
        }
        out
    }

    /// What is left at the end (gemini's last message).
    pub fn flush(&mut self) -> Option<Step> {
        if self.pending.trim().is_empty() {
            self.pending.clear();
            return None;
        }
        let t = std::mem::take(&mut self.pending);
        self.summary = t.trim().to_string();
        say(&t)
    }
}

// ---------- the computer's time zone ----------

/// The IANA name of this computer's time zone (for the daily schedules): TZ, else the zone /etc/localtime points to
/// (macOS and Linux); None elsewhere (the server's own is used).
pub fn time_zone() -> Option<String> {
    let valid = |s: &str| {
        !s.is_empty() && s.contains('/') && s.chars().all(|c| c.is_ascii_alphanumeric() || "/_-+".contains(c))
    };
    if let Ok(tz) = std::env::var("TZ") {
        let tz = tz.trim_start_matches(':');
        if valid(tz) {
            return Some(tz.to_string());
        }
    }
    #[cfg(unix)]
    if let Ok(target) = std::fs::read_link("/etc/localtime") {
        let t = target.to_string_lossy();
        if let Some(i) = t.find("zoneinfo/") {
            let name = &t[i + "zoneinfo/".len()..];
            if valid(name) {
                return Some(name.to_string());
            }
        }
    }
    None
}

#[cfg(test)]
mod tests {
    use super::*;

    fn run_in(dir: &Path) -> Run<'_> {
        Run {
            prompt: "Comment hello on task #7",
            mcp_url: "https://organizer.example.com/mcp",
            dir,
        }
    }

    fn settings(vendor: &str) -> Settings {
        Settings {
            vendor: vendor.into(),
            folder: "/Users/anna/boards".into(),
            ..Default::default()
        }
    }

    fn arg_after<'a>(c: &'a Command, flag: &str) -> Option<&'a str> {
        c.args
            .iter()
            .position(|a| a == flag)
            .and_then(|i| c.args.get(i + 1))
            .map(String::as_str)
    }

    #[test]
    fn claude_gets_only_the_organizer_tools_and_a_config_without_the_token() {
        let dir = PathBuf::from("/tmp/run-1");
        let c = build(&settings("claude"), &run_in(&dir), "org_secret").unwrap();
        assert_eq!(c.program, "claude");
        assert_eq!(c.args[..2], ["-p".to_string(), "Comment hello on task #7".to_string()]);
        assert_eq!(arg_after(&c, "--mcp-config"), Some("/tmp/run-1/mcp.json"));
        assert_eq!(arg_after(&c, "--tools"), Some(""));
        assert_eq!(arg_after(&c, "--allowedTools"), Some("mcp__organizer"));
        assert_eq!(arg_after(&c, "--permission-mode"), Some("dontAsk"));
        assert_eq!(arg_after(&c, "--output-format"), Some("stream-json"));
        assert!(c.args.contains(&"--verbose".to_string()) && c.args.contains(&"--strict-mcp-config".to_string()));
        assert!(!c.args.iter().any(|a| a.contains("org_secret")), "never in argv");
        assert!(c.env.is_empty() && c.token_env.is_none(), "nor in the environment");
        assert_eq!(c.cwd, PathBuf::from("/Users/anna/boards"));
        let config = &c.files.iter().find(|(p, _)| p.ends_with("mcp.json")).unwrap().1;
        assert!(
            !config.contains("org_secret"),
            "the configuration points to the token's file"
        );
        let v: Value = serde_json::from_str(config).unwrap();
        assert_eq!(v["mcpServers"]["organizer"]["url"], "https://organizer.example.com/mcp");
        assert!(v["mcpServers"]["organizer"]["headersHelper"]
            .as_str()
            .unwrap()
            .contains("/tmp/run-1/headers.json"));
        let headers = &c.files.iter().find(|(p, _)| p.ends_with("headers.json")).unwrap().1;
        assert_eq!(
            serde_json::from_str::<Value>(headers).unwrap()["Authorization"],
            "Bearer org_secret"
        );
        assert_eq!(
            c.files.iter().find(|(p, _)| p.ends_with("token")).unwrap().1,
            "org_secret"
        );
    }

    #[test]
    fn claude_with_more_tools_a_model_and_folders() {
        let dir = PathBuf::from("/tmp/run-2");
        let s = Settings {
            tools: vec![
                "Read".into(),
                "Bash(git *)".into(),
                " ".into(),
                "Bash(kicad-cli *)".into(),
            ],
            model: "opus".into(),
            effort: "high".into(),
            extra_folders: vec!["/Volumes/Lab".into(), "/Users/anna/specs".into()],
            ..settings("claude")
        };
        let c = build(&s, &run_in(&dir), "org_x").unwrap();
        assert_eq!(arg_after(&c, "--tools"), Some("Read,Bash"));
        assert_eq!(
            arg_after(&c, "--allowedTools"),
            Some("mcp__organizer,Read,Bash(git *),Bash(kicad-cli *)")
        );
        assert_eq!(arg_after(&c, "--model"), Some("opus"));
        assert_eq!(arg_after(&c, "--effort"), Some("high"));
        let dirs: Vec<_> = c
            .args
            .iter()
            .enumerate()
            .filter(|(_, a)| *a == "--add-dir")
            .map(|(i, _)| c.args[i + 1].as_str())
            .collect();
        assert_eq!(dirs, ["/Volumes/Lab", "/Users/anna/specs"]);
    }

    #[test]
    fn codex_reads_the_token_from_its_environment_hidden_from_its_shell() {
        let dir = PathBuf::from("/tmp/run-3");
        let s = Settings {
            model: "gpt-5-codex".into(),
            effort: "high".into(),
            ..settings("codex")
        };
        let c = build(&s, &run_in(&dir), "org_secret").unwrap();
        assert_eq!((c.program.as_str(), c.args[0].as_str()), ("codex", "exec"));
        assert_eq!(c.token_env, Some("ORGANIZER_TOKEN"));
        assert!(!c.args.iter().any(|a| a.contains("org_secret")));
        assert!(c.args.contains(&"--json".to_string()));
        assert_eq!(arg_after(&c, "--sandbox"), Some("read-only"));
        assert_eq!(arg_after(&c, "-C"), Some("/Users/anna/boards"));
        assert_eq!(arg_after(&c, "-m"), Some("gpt-5-codex"));
        for want in [
            r#"mcp_servers.organizer.url="https://organizer.example.com/mcp""#,
            r#"mcp_servers.organizer.bearer_token_env_var="ORGANIZER_TOKEN""#,
            r#"shell_environment_policy.exclude=["ORGANIZER_TOKEN"]"#,
            r#"model_reasoning_effort="high""#,
        ] {
            assert!(c.args.iter().any(|a| a == want), "{want} in {:?}", c.args);
        }
        assert_eq!(c.args.last().unwrap(), "Comment hello on task #7");
        let w = Settings {
            tools: vec!["workspace-write".into(), "network".into()],
            ..settings("codex")
        };
        let c = build(&w, &run_in(&dir), "t").unwrap();
        assert_eq!(arg_after(&c, "--sandbox"), Some("workspace-write"));
        assert!(c
            .args
            .iter()
            .any(|a| a == "sandbox_workspace_write.network_access=true"));
    }

    #[test]
    fn gemini_and_qwen_get_a_settings_file_of_their_own() {
        let dir = PathBuf::from("/tmp/run-4");
        for (vendor, var) in [
            ("gemini", "GEMINI_CLI_SYSTEM_SETTINGS_PATH"),
            ("qwen", "QWEN_CODE_SYSTEM_SETTINGS_PATH"),
        ] {
            let s = Settings {
                model: "pro".into(),
                extra_folders: vec!["/a".into(), "/b".into()],
                ..settings(vendor)
            };
            let c = build(&s, &run_in(&dir), "org_secret").unwrap();
            assert_eq!(c.program, vendor);
            assert_eq!(arg_after(&c, "-p"), Some("Comment hello on task #7"));
            assert_eq!(arg_after(&c, "--allowed-mcp-server-names"), Some("organizer"));
            assert_eq!(arg_after(&c, "--include-directories"), Some("/a,/b"));
            assert_eq!(c.env, [(var.to_string(), "/tmp/run-4/settings.json".to_string())]);
            assert!(!c.args.iter().any(|a| a.contains("org_secret")));
            let v: Value =
                serde_json::from_str(&c.files.iter().find(|(p, _)| p.ends_with("settings.json")).unwrap().1).unwrap();
            assert_eq!(
                v["mcpServers"]["organizer"]["httpUrl"],
                "https://organizer.example.com/mcp"
            );
            assert_eq!(v["mcpServers"]["organizer"]["trust"], true);
            assert_eq!(
                v["mcpServers"]["organizer"]["headers"]["Authorization"],
                "Bearer org_secret"
            );
        }
    }

    #[test]
    fn custom_commands_fill_their_placeholders_inside_the_arguments() {
        let dir = PathBuf::from("/tmp/run-5");
        let s = Settings {
            command:
                r#"my-agent --mcp {mcp_config} --token-file={token_file} --url "{mcp_url}" -m '{model}' -- {prompt}"#
                    .into(),
            model: "small one".into(),
            ..settings("custom")
        };
        let c = build(&s, &run_in(&dir), "org_secret").unwrap();
        assert_eq!(c.program, "my-agent");
        assert_eq!(
            c.args,
            [
                "--mcp",
                "/tmp/run-5/mcp.json",
                "--token-file=/tmp/run-5/token",
                "--url",
                "https://organizer.example.com/mcp",
                "-m",
                "small one",
                "--",
                "Comment hello on task #7"
            ]
        );
        // A prompt with quotes and $ stays one argument, untouched.
        let tricky = Run {
            prompt: "it's \"$HOME\"; rm -rf /",
            ..run_in(&dir)
        };
        let c = build(&s, &tricky, "t").unwrap();
        assert_eq!(c.args.last().unwrap(), "it's \"$HOME\"; rm -rf /");
        assert!(build(
            &Settings {
                command: "  ".into(),
                ..settings("custom")
            },
            &run_in(&dir),
            "t"
        )
        .is_err());
        assert!(build(&settings("nope"), &run_in(&dir), "t").is_err());
    }

    #[test]
    fn splits_a_template_like_a_shell_without_expanding() {
        assert_eq!(
            split(r#"a 'b c' "d \"e\"" f\ g '' $HOME"#).unwrap(),
            ["a", "b c", "d \"e\"", "f g", "", "$HOME"]
        );
        assert!(split("a 'b").is_err());
        assert!(split("a \"b").is_err());
        assert!(split("   ").unwrap().is_empty());
    }

    #[test]
    fn the_preview_shows_what_runs() {
        let p = preview(&settings("claude"));
        assert!(
            p.starts_with("claude -p '<prompt>' --mcp-config '<run>/mcp.json'")
                || p.starts_with("claude -p <prompt> --mcp-config <run>/mcp.json"),
            "{p}"
        );
        assert!(p.contains("--allowedTools mcp__organizer"), "{p}");
        assert!(!p.contains("<token>"), "{p}");
        assert!(preview(&settings("nope")).contains("Unknown vendor"));
    }

    #[test]
    fn finds_programs_in_the_path_given() {
        let dir = std::env::temp_dir().join(format!("organizer-path-{}", std::process::id()));
        let _ = std::fs::remove_dir_all(&dir);
        let (a, b) = (dir.join("a"), dir.join("b"));
        std::fs::create_dir_all(&a).unwrap();
        std::fs::create_dir_all(&b).unwrap();
        let name = if cfg!(windows) { "fake-agent.exe" } else { "fake-agent" };
        std::fs::write(b.join(name), "#!/bin/sh\n").unwrap();
        #[cfg(unix)]
        {
            use std::os::unix::fs::PermissionsExt;
            std::fs::write(a.join("fake-agent"), "not runnable").unwrap(); // first in the PATH, but not executable
            std::fs::set_permissions(b.join(name), std::fs::Permissions::from_mode(0o755)).unwrap();
        }
        let path = std::env::join_paths([&a, &b]).unwrap();
        assert_eq!(find_program("fake-agent", &path), Some(b.join(name)));
        assert_eq!(find_program("not-there", &path), None);
        assert_eq!(
            find_program(&b.join(name).display().to_string(), &path),
            Some(b.join(name))
        );
        assert_eq!(find_program("", &path), None);
        std::fs::remove_dir_all(&dir).unwrap();
    }

    #[test]
    #[cfg(unix)]
    fn the_login_path_has_the_usual_places() {
        let p = login_path();
        let dirs: Vec<PathBuf> = std::env::split_paths(&p).collect();
        assert!(dirs.contains(&home().join(".local/bin")));
        assert!(dirs.contains(&PathBuf::from("/usr/bin")));
        let unique: std::collections::HashSet<_> = dirs.iter().collect();
        assert_eq!(unique.len(), dirs.len(), "no duplicates");
        assert_eq!(between("motd\n__M__/a:/b__M__", "__M__").as_deref(), Some("/a:/b"));
        assert_eq!(between("nothing", "__M__"), None);
    }

    #[test]
    fn reads_claude_stream_json() {
        let mut o = Output::default();
        let lines = [
            r#"{"type":"system","subtype":"init","tools":["mcp__organizer__task_comment"]}"#,
            r#"{"type":"assistant","message":{"content":[{"type":"text","text":"I'll comment on the task."},{"type":"tool_use","name":"mcp__organizer__task_comment","input":{"id":7,"text":"hello"}}]}}"#,
            r#"{"type":"user","message":{"content":[{"type":"tool_result","is_error":true,"content":[{"type":"text","text":"Task not found"}]}]}}"#,
            r#"{"type":"result","subtype":"success","is_error":false,"result":"Commented hello on task 7."}"#,
        ];
        let steps: Vec<Step> = lines.iter().flat_map(|l| o.line(l)).collect();
        assert_eq!(
            steps,
            [
                Step {
                    kind: "say",
                    text: "I'll comment on the task.".into()
                },
                Step {
                    kind: "run",
                    text: "task_comment: hello".into()
                },
                Step {
                    kind: "error",
                    text: "Task not found".into()
                },
            ]
        );
        assert_eq!(o.summary, "Commented hello on task 7.");
        assert!(o.failed.is_none());
        let mut bad = Output::default();
        bad.line(r#"{"type":"result","subtype":"error_max_turns","is_error":true}"#);
        assert_eq!(bad.failed.as_deref(), Some("error_max_turns"));
    }

    #[test]
    fn reads_codex_json_events() {
        let mut o = Output::default();
        let lines = [
            r#"{"type":"thread.started","thread_id":"x"}"#,
            r#"{"type":"item.started","item":{"id":"1","type":"mcp_tool_call","server":"organizer","tool":"task_get","arguments":{"id":7},"status":"in_progress"}}"#,
            r#"{"type":"item.completed","item":{"id":"1","type":"mcp_tool_call","server":"organizer","tool":"task_get","status":"failed","error":{"message":"denied"}}}"#,
            r#"{"type":"item.started","item":{"id":"2","type":"command_execution","command":"ls -la","status":"in_progress"}}"#,
            r#"{"type":"item.completed","item":{"id":"3","type":"agent_message","text":"Done: 3 items low."}}"#,
            r#"{"type":"turn.completed","usage":{"input_tokens":10}}"#,
        ];
        let steps: Vec<Step> = lines.iter().flat_map(|l| o.line(l)).collect();
        assert_eq!(
            steps,
            [
                Step {
                    kind: "run",
                    text: r#"task_get: {"id":7}"#.into()
                },
                Step {
                    kind: "error",
                    text: "task_get: denied".into()
                },
                Step {
                    kind: "run",
                    text: "shell: ls -la".into()
                },
                Step {
                    kind: "say",
                    text: "Done: 3 items low.".into()
                },
            ]
        );
        assert_eq!(o.summary, "Done: 3 items low.");
        o.line(r#"{"type":"turn.failed","error":{"message":"rate limited"}}"#);
        assert_eq!(o.failed.as_deref(), Some("rate limited"));
    }

    #[test]
    fn reads_gemini_stream_json_and_plain_text() {
        let mut o = Output::default();
        let mut steps = vec![];
        for l in [
            r#"{"type":"init","session_id":"s"}"#,
            r#"{"type":"message","role":"assistant","content":"Looking at ","delta":true}"#,
            r#"{"type":"message","role":"assistant","content":"the task.","delta":true}"#,
            r#"{"type":"tool_use","tool_name":"task_comment","parameters":{"id":7,"text":"hello"}}"#,
            r#"{"type":"tool_result","status":"error","error":{"message":"not allowed"}}"#,
            r#"{"type":"message","role":"assistant","content":"All done","delta":true}"#,
            r#"{"type":"result","status":"success"}"#,
        ] {
            steps.extend(o.line(l));
        }
        steps.extend(o.flush());
        assert_eq!(
            steps,
            [
                Step {
                    kind: "say",
                    text: "Looking at the task.".into()
                },
                Step {
                    kind: "run",
                    text: "task_comment: hello".into()
                },
                Step {
                    kind: "error",
                    text: "not allowed".into()
                },
                Step {
                    kind: "say",
                    text: "All done".into()
                },
            ]
        );
        assert_eq!(o.summary, "All done");
        let mut plain = Output::default();
        assert_eq!(
            plain.line("just text"),
            [Step {
                kind: "say",
                text: "just text".into()
            }]
        );
        assert!(plain.line("   ").is_empty());
        let long = "x".repeat(1000);
        assert_eq!(plain.line(&long)[0].text.chars().count(), STEP_MAX);
    }

    #[test]
    fn knows_the_time_zone_by_its_name() {
        if let Some(tz) = time_zone() {
            assert!(tz.contains('/') && !tz.starts_with('/'), "{tz}");
        }
    }
}
