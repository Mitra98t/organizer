// This computer's connected folders end to end: the app's side (computer.rs, foldershare.rs) against a real Organizer
// server, the Go one (go/bin/organizer: `make go-build`; ORGANIZER_SERVER_BIN for another one), with a temporary
// data folder on a free port. The page's part is done here by hand with the session, as native.js does it: an API
// token made with the session, then "Connect a folder" (the folder dialog is a list of answers given in advance).
// Without the server's executable the test says so and passes.
#![cfg(not(any(target_os = "android", target_os = "ios")))]

use organizer_app_lib::computer::{PickPrompt, Picker, Sharing};
use reqwest::{header, Client, Method, StatusCode};
use serde_json::{json, Value};
use std::{
    collections::VecDeque,
    fs,
    net::TcpListener,
    path::{Path, PathBuf},
    process::{Child, Command, Stdio},
    sync::{Arc, Mutex},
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

/// The app's page: the session cookie and the server's API.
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

    async fn bytes(&self, path: &str) -> (StatusCode, Vec<u8>) {
        let res = self
            .http
            .get(format!("{}/api{path}", self.url))
            .header(header::COOKIE, &self.cookie)
            .send()
            .await
            .unwrap();
        (res.status(), res.bytes().await.unwrap().to_vec())
    }

    async fn upload(&self, path: &str, body: Vec<u8>) -> (StatusCode, Value) {
        let res = self
            .http
            .post(format!("{}/api{path}", self.url))
            .header("X-Requested-With", "organizer")
            .header(header::COOKIE, &self.cookie)
            .header(header::CONTENT_TYPE, "application/octet-stream")
            .body(body)
            .send()
            .await
            .unwrap();
        let status = res.status();
        (
            status,
            serde_json::from_str(&res.text().await.unwrap()).unwrap_or(Value::Null),
        )
    }

    async fn folder(&self, name: &str) -> Option<Value> {
        let list = self.ok(Method::GET, "/folders", None).await;
        list.as_array().unwrap().iter().find(|f| f["name"] == name).cloned()
    }

    /// "Connect a folder" in the app: the request to this computer, then its outcome.
    async fn connect(&self, read_only: bool) -> Value {
        let id = self
            .ok(
                Method::POST,
                "/folders/pick",
                Some(json!({ "host": HOST, "read_only": read_only })),
            )
            .await["id"]
            .as_str()
            .unwrap()
            .to_string();
        let end = Instant::now() + Duration::from_secs(20);
        while Instant::now() < end {
            let r = self.ok(Method::GET, &format!("/folders/pick/{id}"), None).await;
            if r["status"] != "waiting" {
                return r;
            }
            tokio::time::sleep(Duration::from_millis(100)).await;
        }
        panic!("timeout: the folder chosen");
    }
}

async fn until<F: std::future::Future<Output = bool>>(what: &str, mut f: impl FnMut() -> F) {
    let end = Instant::now() + Duration::from_secs(20);
    while Instant::now() < end {
        if f().await {
            return;
        }
        tokio::time::sleep(Duration::from_millis(100)).await;
    }
    panic!("timeout: {what}");
}

/// Bytes that are not all the same (a piece out of place shows).
fn noise(n: usize, seed: u32) -> Vec<u8> {
    let mut x = seed;
    (0..n)
        .map(|_| {
            x = x.wrapping_mul(1_664_525).wrapping_add(1_013_904_223);
            (x >> 24) as u8
        })
        .collect()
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
        .env("FOLDER_WAIT_MS", "5000")
        // Approved devices are on for a new instance: the page's session here has no device cookie. They have their
        // own test (devices_e2e.rs); this one is about the folders.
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
    until("the server up", || async {
        http.get(format!("{}/healthz", srv.url))
            .send()
            .await
            .is_ok_and(|r| r.status().is_success())
    })
    .await;
    Some(srv)
}

#[tokio::test(flavor = "multi_thread", worker_threads = 4)]
async fn serves_folders_through_the_server() {
    let dir = std::env::temp_dir().join(format!("organizer-e2e-{}", std::process::id()));
    let _ = fs::remove_dir_all(&dir);
    fs::create_dir_all(&dir).unwrap();
    let dir = dir.canonicalize().unwrap();
    let Some(srv) = start(&dir).await else {
        eprintln!("no server executable (make go-build, or ORGANIZER_SERVER_BIN): skipped");
        let _ = fs::remove_dir_all(&dir);
        return;
    };
    let base = format!("{}/", srv.url); // as servers.rs keeps it

    // The folders of this computer: a file server's share, one read only, and one `org files run` had.
    let nas = dir.join("nas");
    fs::create_dir_all(nas.join("Boards/Relè; rev B")).unwrap();
    fs::write(nas.join("Boards/note one.txt"), "hello").unwrap();
    fs::write(nas.join("Boards/Relè; rev B/relay-datasheet.pdf"), "%PDF-1.4 fake").unwrap();
    fs::write(nas.join("empty.txt"), "").unwrap();
    fs::write(nas.join(".secret"), "no").unwrap();
    let big = noise(9 * 1048576 + 123, 7); // more than two pieces of 4 MiB
    fs::write(nas.join("big.bin"), &big).unwrap();
    fs::write(dir.join("outside.txt"), "outside").unwrap();
    #[cfg(unix)]
    {
        std::os::unix::fs::symlink(dir.join("outside.txt"), nas.join("escape.txt")).unwrap();
        std::os::unix::fs::symlink(&dir, nas.join("up")).unwrap();
    }
    let specs = dir.join("Specs");
    fs::create_dir_all(&specs).unwrap();
    fs::write(specs.join("readme.txt"), "read only").unwrap();
    let lab = dir.join("Lab");
    fs::create_dir_all(&lab).unwrap();
    fs::write(lab.join("bench.csv"), "a,b\n1,2\n").unwrap();

    // The first account, and its session in the app.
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
        http: http.clone(),
        url: srv.url.clone(),
        cookie,
    };

    // "This computer shares folders" turned on: native.js makes the token with the session.
    let t = page
        .ok(
            Method::POST,
            "/tokens",
            Some(json!({ "name": format!("Organizer app on {HOST}") })),
        )
        .await;
    let token = t["token"].as_str().unwrap().to_string();
    let token_id = t["id"].as_i64();
    assert!(
        t["workspace_id"].is_null(),
        "a token for all of the person's workspaces, like the CLI's"
    );

    // A folder `org files run` served before (registered by `org files connect` with a token of its own).
    let cli_token = page
        .ok(Method::POST, "/tokens", Some(json!({ "name": "cli lab-pc" })))
        .await["token"]
        .as_str()
        .unwrap()
        .to_string();
    let me = page.ok(Method::GET, "/me", None).await;
    let ws = me["workspace"]["id"].as_i64().unwrap();
    let res = http
        .post(format!("{}/api/folders", srv.url))
        .bearer_auth(&cli_token)
        .header("X-Workspace", ws.to_string())
        .header(header::CONTENT_TYPE, "application/json")
        .body(json!({ "name": "Lab", "host": HOST, "write": true }).to_string())
        .send()
        .await
        .unwrap();
    let lab_id = serde_json::from_str::<Value>(&res.text().await.unwrap()).unwrap()["id"]
        .as_i64()
        .unwrap();
    let cli_file = dir.join("cli/organizer/folders.json");
    fs::create_dir_all(cli_file.parent().unwrap()).unwrap();
    let other = json!({ "id": 99, "name": "Elsewhere", "path": "/nowhere", "write": true, "mounted": false,
        "server": "https://organizer.example.com", "workspace": 1 });
    fs::write(
        &cli_file,
        json!({ "folders": [
            { "id": lab_id, "name": "Lab", "path": lab, "write": true, "mounted": false, "server": srv.url, "workspace": ws },
            other,
        ] })
        .to_string(),
    )
    .unwrap();

    // The folder dialog: the answers in order (None: cancelled).
    let choices: Arc<Mutex<VecDeque<Option<PathBuf>>>> = Arc::default();
    let asked: Arc<Mutex<Vec<String>>> = Arc::default();
    let picker: Picker = {
        let (choices, asked) = (choices.clone(), asked.clone());
        Arc::new(move |p: &PickPrompt| {
            asked
                .lock()
                .unwrap()
                .push(format!("{} {} {}", p.workspace, p.user, p.write));
            choices.lock().unwrap().pop_front().flatten()
        })
    };
    let app = dir.join("app/folders.json");
    let sharing = Sharing::new(
        tokio::runtime::Handle::current(),
        app.clone(),
        HOST.into(),
        "en",
        Some(picker),
    )
    .with_cli_file(cli_file.clone());
    sharing.enable(&base, "anna", token.clone(), token_id).unwrap();
    assert!(
        !fs::read_to_string(&app).unwrap().contains(&token),
        "the token is never in the file"
    );

    // This computer appears in "Connect a folder", able to open the dialog.
    until("this computer in Connect a folder", || async {
        page.ok(Method::GET, "/folders/computers", None).await == json!([{ "host": HOST, "pick": true }])
    })
    .await;

    // Connected from the app: the dialog opens here, the folder takes its own name.
    choices.lock().unwrap().push_back(Some(nas.clone()));
    let r = page.connect(false).await;
    assert_eq!(
        (r["status"].as_str(), r["name"].as_str()),
        (Some("done"), Some("nas")),
        "{r}"
    );
    let nas_id = r["folder"].as_f64().unwrap() as i64;
    assert_eq!(
        asked.lock().unwrap()[0],
        format!("{} anna true", me["workspace"]["name"].as_str().unwrap())
    );
    until("nas online", || async {
        page.folder("nas").await.is_some_and(|f| f["online"] == true)
    })
    .await;

    // Browsed: folders first, no hidden files, no links leading out.
    let ls = page.ok(Method::GET, &format!("/folders/{nas_id}/ls"), None).await;
    let names: Vec<_> = ls["entries"]
        .as_array()
        .unwrap()
        .iter()
        .map(|e| e["name"].as_str().unwrap())
        .collect();
    assert_eq!(names, ["Boards", "big.bin", "empty.txt"]);
    let ls = page
        .ok(Method::GET, &format!("/folders/{nas_id}/ls?path=Boards"), None)
        .await;
    assert_eq!(ls["entries"][0]["name"], "Relè; rev B");
    let found = page
        .ok(Method::GET, &format!("/folders/{nas_id}/find?q=RELAY%20data"), None)
        .await;
    assert_eq!(found["entries"][0]["path"], "Boards/Relè; rev B/relay-datasheet.pdf");

    // Read in pieces, whole, three at once.
    let reads = futures_like_join(&page, &format!("/folders/{nas_id}/file?path=big.bin"), 3).await;
    for (s, b) in reads {
        assert_eq!(s, StatusCode::OK);
        assert!(b == big, "the file arrives whole");
    }
    let (s, b) = page.bytes(&format!("/folders/{nas_id}/file?path=empty.txt")).await;
    assert_eq!((s, b.len()), (StatusCode::OK, 0));

    // Nothing outside the folder, whatever is asked.
    for p in ["../outside.txt", "Boards/../../outside.txt"] {
        assert_eq!(
            page.bytes(&format!("/folders/{nas_id}/file?path={p}")).await.0,
            StatusCode::BAD_REQUEST,
            "{p}"
        );
    }
    let mut hidden = vec![".secret"];
    if cfg!(unix) {
        hidden.extend(["escape.txt", "up/outside.txt"]);
    }
    for p in hidden {
        assert_eq!(
            page.bytes(&format!("/folders/{nas_id}/file?path={p}")).await.0,
            StatusCode::NOT_FOUND,
            "{p}"
        );
    }
    let (s, _) = page
        .upload(&format!("/folders/{nas_id}/file?path=up&name=x.txt"), b"x".to_vec())
        .await;
    if cfg!(unix) {
        assert_eq!(s, StatusCode::NOT_FOUND);
    }
    assert!(!dir.join("x.txt").exists());

    // Writing adds and never overwrites; a large file arrives whole.
    let (s, v) = page
        .upload(
            &format!("/folders/{nas_id}/file?path=Boards&name=note%20one.txt"),
            b"another".to_vec(),
        )
        .await;
    assert_eq!(
        (s, v["path"].as_str()),
        (StatusCode::OK, Some("Boards/note one (2).txt")),
        "{v}"
    );
    assert_eq!(fs::read_to_string(nas.join("Boards/note one.txt")).unwrap(), "hello");
    assert_eq!(
        fs::read_to_string(nas.join("Boards/note one (2).txt")).unwrap(),
        "another"
    );
    let up = noise(6 * 1048576, 3);
    let (s, v) = page
        .upload(&format!("/folders/{nas_id}/file?path=&name=up.bin"), up.clone())
        .await;
    assert_eq!((s, v["path"].as_str()), (StatusCode::OK, Some("up.bin")), "{v}");
    assert!(fs::read(nas.join("up.bin")).unwrap() == up);
    let v = page
        .ok(
            Method::POST,
            &format!("/folders/{nas_id}/dir"),
            Some(json!({ "path": "Boards", "name": "Rev C" })),
        )
        .await;
    assert_eq!(v["path"], "Boards/Rev C");
    assert!(nas.join("Boards/Rev C").is_dir());

    // Read only, chosen as such in the app.
    choices.lock().unwrap().push_back(Some(specs.clone()));
    let r = page.connect(true).await;
    assert_eq!(r["name"], "Specs", "{r}");
    let specs_id = r["folder"].as_f64().unwrap() as i64;
    until("Specs online", || async {
        page.folder("Specs").await.is_some_and(|f| f["online"] == true)
    })
    .await;
    let (s, v) = page
        .upload(&format!("/folders/{specs_id}/file?path=&name=new.txt"), b"x".to_vec())
        .await;
    assert_eq!(s, StatusCode::FORBIDDEN, "{v}");
    assert_eq!(
        page.bytes(&format!("/folders/{specs_id}/file?path=readme.txt")).await.1,
        b"read only"
    );

    // The same folder again keeps its name and its id; cancelled; the whole home refused.
    choices.lock().unwrap().push_back(Some(nas.clone()));
    let r = page.connect(false).await;
    assert_eq!(
        (r["name"].as_str(), r["folder"].as_f64()),
        (Some("nas"), Some(nas_id as f64)),
        "{r}"
    );
    choices.lock().unwrap().push_back(None);
    let r = page.connect(false).await;
    assert_eq!(r["status"], "error");
    assert!(
        r["message"].as_str().unwrap().contains("No folder chosen on lab-pc"),
        "{r}"
    );
    #[allow(deprecated)]
    choices.lock().unwrap().push_back(std::env::home_dir());
    let r = page.connect(false).await;
    assert!(r["message"].as_str().unwrap().contains("Not the whole computer"), "{r}");

    // A file server gone: said as such, and nothing is written in its place.
    let moved = dir.join("nas-away");
    fs::rename(&nas, &moved).unwrap();
    let (s, v) = page.call(Method::GET, &format!("/folders/{nas_id}/ls"), None).await;
    assert_eq!(s, StatusCode::CONFLICT);
    assert!(v["error"].as_str().unwrap().contains("not there now on lab-pc"), "{v}");
    let st = sharing.status(&base);
    let f = st.folders.iter().find(|f| f.id == nas_id).unwrap();
    assert_eq!(f.problem, Some("unmounted"));
    fs::rename(&moved, &nas).unwrap();
    page.ok(Method::GET, &format!("/folders/{nas_id}/ls"), None).await;
    assert_eq!(
        sharing
            .status(&base)
            .folders
            .iter()
            .find(|f| f.id == nas_id)
            .unwrap()
            .problem,
        None
    );

    // The card: on, connected, the folders online, the CLI's folder of this server noticed.
    let st = sharing.status(&base);
    assert!(st.enabled && st.connected && st.error.is_none(), "{st:?}");
    assert_eq!(st.host, HOST);
    assert_eq!(st.cli, ["Lab"]);
    assert!(st.folders.iter().all(|f| f.online), "{st:?}");
    assert_eq!(
        st.folders.iter().find(|f| f.id == nas_id).unwrap().place,
        "nas",
        "only the last part of the path"
    );

    // The CLI's folder taken over: same id, served by the app, gone from the CLI's list (the other server's stays).
    assert_eq!(sharing.take_cli(&base).unwrap(), 1);
    let cli: Value = serde_json::from_slice(&fs::read(&cli_file).unwrap()).unwrap();
    assert_eq!(cli["folders"], json!([other]));
    until("Lab online", || async {
        page.folder("Lab").await.is_some_and(|f| f["online"] == true)
    })
    .await;
    let (_, b) = page.bytes(&format!("/folders/{lab_id}/file?path=bench.csv")).await;
    assert_eq!(b, b"a,b\n1,2\n");
    assert!(sharing.status(&base).cli.is_empty());

    // Disconnected from the app: forgotten here.
    page.ok(Method::DELETE, &format!("/folders/{specs_id}"), None).await;
    until("Specs gone", || async {
        sharing.status(&base).folders.iter().all(|f| f.id != specs_id)
    })
    .await;
    assert!(!fs::read_to_string(&app).unwrap().contains("Specs"));
    // From the card: disconnected on the server too.
    sharing.disconnect(&base, lab_id).await.unwrap();
    assert!(page.folder("Lab").await.is_none());
    assert!(page.folder("nas").await.is_some_and(|f| f["online"] == true));

    // Turned off: offline, out of "Connect a folder", the folder kept for next time.
    assert_eq!(sharing.disable(&base).unwrap(), token_id);
    until("nas offline", || async {
        page.folder("nas").await.is_some_and(|f| f["online"] == false)
    })
    .await;
    until("this computer gone", || async {
        page.ok(Method::GET, "/folders/computers", None).await == json!([])
    })
    .await;
    let st = sharing.status(&base);
    assert!(!st.enabled && st.folders.len() == 1);

    // On again with a new token: the same folder served again.
    let t = page
        .ok(
            Method::POST,
            "/tokens",
            Some(json!({ "name": "Organizer app on lab-pc" })),
        )
        .await;
    sharing
        .enable(&base, "anna", t["token"].as_str().unwrap().into(), t["id"].as_i64())
        .unwrap();
    until("nas online again", || async {
        page.folder("nas").await.is_some_and(|f| f["online"] == true)
    })
    .await;

    // The token revoked in Settings → CLI and tokens: no answer gets through, and the server ends the stream (Go
    // server, 1cdf22a); the app's next connection is refused and the card says why.
    page.ok(Method::DELETE, &format!("/tokens/{}", t["id"]), None).await;
    let (s, _) = page.call(Method::GET, &format!("/folders/{nas_id}/ls"), None).await;
    assert_eq!(s, StatusCode::CONFLICT, "no answer (FOLDER_WAIT_MS)");
    until("the card says the token is refused", || async {
        sharing.status(&base).error.map(|e| e.status) == Some(401)
    })
    .await;
    sharing.stop_all();
    drop(srv);
}

/// The same download n times at once.
async fn futures_like_join(page: &Page, path: &str, n: usize) -> Vec<(StatusCode, Vec<u8>)> {
    let mut tasks = vec![];
    for _ in 0..n {
        let (http, url, cookie, path) = (
            page.http.clone(),
            page.url.clone(),
            page.cookie.clone(),
            path.to_string(),
        );
        tasks.push(tokio::spawn(async move {
            let p = Page { http, url, cookie };
            p.bytes(&path).await
        }));
    }
    let mut out = vec![];
    for t in tasks {
        out.push(t.await.unwrap());
    }
    out
}
