// The device secret end to end: the app's side (device.rs: hello, state, ensure) against a real Organizer server, the
// Go one (go/bin/organizer: `make go-build`; ORGANIZER_SERVER_BIN for another one), with a temporary data folder on a
// free port and approved devices on (a new instance). The code is approved from the server's terminal, as an owner
// would (`organizer devices approve CODE fede`). The webview and the keychain are stand-ins here: the real ones are
// tried by hand (native/README.md). Without the server's executable the test says so and passes.
#![cfg(not(any(target_os = "android", target_os = "ios")))]

use organizer_app_lib::device::{self, Jar, Outcome, Pairing, Remote, Secrets, Status};
use std::{
    cell::RefCell,
    collections::HashMap,
    fs,
    net::TcpListener,
    path::{Path, PathBuf},
    process::{Child, Command, Stdio},
    time::{Duration, Instant},
};
use url::Url;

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

struct Server {
    child: Child,
    bin: PathBuf,
    url: Url,
    dir: PathBuf,
}

impl Drop for Server {
    fn drop(&mut self) {
        let _ = self.child.kill();
        let _ = self.child.wait();
        let _ = fs::remove_dir_all(&self.dir);
    }
}

impl Server {
    /// `organizer devices …` on the server's data, as its owner would type it.
    fn command(&self, args: &[&str]) -> (bool, String) {
        let out = Command::new(&self.bin)
            .current_dir(root())
            .env("DATA_DIR", self.dir.join("data"))
            .arg("devices")
            .args(args)
            .output()
            .unwrap();
        let text = String::from_utf8_lossy(&out.stdout).into_owned() + &String::from_utf8_lossy(&out.stderr);
        (out.status.success(), text)
    }
}

fn start(dir: &Path) -> Option<Server> {
    let bin = server_bin()?;
    let port = TcpListener::bind("127.0.0.1:0").unwrap().local_addr().unwrap().port();
    let log = fs::File::create(dir.join("server.log")).unwrap();
    let child = Command::new(&bin)
        .current_dir(root())
        .env("DATA_DIR", dir.join("data"))
        .env("PORT", port.to_string())
        .env("HOST", "127.0.0.1")
        .env_remove("DEVICES")
        .stdout(Stdio::null())
        .stderr(log)
        .spawn()
        .unwrap();
    let srv = Server {
        child,
        bin,
        url: Url::parse(&format!("http://127.0.0.1:{port}/")).unwrap(),
        dir: dir.to_path_buf(),
    };
    let end = Instant::now() + Duration::from_secs(20);
    while Instant::now() < end {
        if ureq::get(srv.url.join("healthz").unwrap().as_str()).call().is_ok() {
            return Some(srv);
        }
        std::thread::sleep(Duration::from_millis(100));
    }
    panic!("timeout: the server up");
}

/// The cookies of a Set-Cookie answer, as a Cookie header.
fn cookies_of(res: &ureq::http::Response<ureq::Body>) -> String {
    res.headers()
        .get_all("set-cookie")
        .iter()
        .filter_map(|v| v.to_str().ok()?.split(';').next().map(str::to_string))
        .collect::<Vec<_>>()
        .join("; ")
}

/// The pairing code the page would show: GET api/devices/state with the device's cookie.
fn code_of(srv: &Server, secret: &str) -> String {
    let mut res = device::agent()
        .get(srv.url.join("api/devices/state").unwrap().as_str())
        .header("Cookie", format!("dev={secret}"))
        .call()
        .unwrap();
    let v: serde_json::Value = res.body_mut().read_json().unwrap();
    assert_eq!(v["required"], true, "approved devices are on: {v}");
    v["code"].as_str().expect("a pending device has a code").to_string()
}

#[derive(Default)]
struct Keychain(RefCell<HashMap<String, String>>);
impl Secrets for Keychain {
    fn get(&self, o: &str) -> Result<Option<String>, String> {
        Ok(self.0.borrow().get(o).cloned())
    }
    fn set(&self, o: &str, s: &str) -> Result<(), String> {
        self.0.borrow_mut().insert(o.into(), s.into());
        Ok(())
    }
    fn delete(&self, o: &str) -> Result<(), String> {
        self.0.borrow_mut().remove(o);
        Ok(())
    }
}

#[derive(Default)]
struct Webview(RefCell<Option<String>>);
impl Jar for Webview {
    fn get(&self, _: &Url) -> Option<String> {
        self.0.borrow().clone()
    }
    fn set(&self, _: &Url, s: &str) -> Result<(), String> {
        *self.0.borrow_mut() = Some(s.into());
        Ok(())
    }
}

#[test]
fn pairs_and_keeps_the_device() {
    let dir = std::env::temp_dir().join(format!("organizer-devices-e2e-{}", std::process::id()));
    let _ = fs::remove_dir_all(&dir);
    fs::create_dir_all(&dir).unwrap();
    let Some(srv) = start(&dir) else {
        eprintln!("no server executable (make go-build, or ORGANIZER_SERVER_BIN): skipped");
        let _ = fs::remove_dir_all(&dir);
        return;
    };

    // The first account, from a browser (its device is the first approved one).
    let res = device::agent()
        .post(srv.url.join("api/setup").unwrap().as_str())
        .header("X-Requested-With", "organizer")
        .send_json(serde_json::json!({ "username": "fede", "password": "test-password" }))
        .unwrap();
    assert_eq!(res.status().as_u16(), 200, "setup");
    let browser = cookies_of(&res);

    // The app's first start: hello, the cookie in the webview and the secret in the keychain.
    let remote = Remote::new(&srv.url);
    assert!(remote.name.starts_with("Organizer app on "));
    let (keychain, webview) = (Keychain::default(), Webview::default());
    assert_eq!(
        device::ensure(&srv.url, &keychain, &webview, Some(&remote)).unwrap(),
        Outcome::New
    );
    let secret = webview.get(&srv.url).unwrap();
    let origin = srv.url.origin().ascii_serialization();
    assert_eq!(keychain.get(&origin).unwrap().as_deref(), Some(secret.as_str()));
    assert_eq!(remote.state(&secret).unwrap(), Status::Known("pending".into()));

    // The owner approves the code the pairing page shows.
    let (ok, out) = srv.command(&["approve", &code_of(&srv, &secret), "fede"]);
    assert!(ok, "approve: {out}");
    assert_eq!(remote.state(&secret).unwrap(), Status::Known("approved".into()));
    let (_, list) = srv.command(&[]);
    assert!(list.contains("Organizer app on "), "the device under its name: {list}");

    // A restart: the same device. The webview lost its data: the keychain puts it back, still approved.
    assert_eq!(
        device::ensure(&srv.url, &keychain, &webview, Some(&remote)).unwrap(),
        Outcome::Kept
    );
    let lost = Webview::default();
    assert_eq!(
        device::ensure(&srv.url, &keychain, &lost, Some(&remote)).unwrap(),
        Outcome::Restored
    );
    assert_eq!(lost.get(&srv.url).as_deref(), Some(secret.as_str()));

    // Revoked from Settings → Devices (here with the browser's session): the app starts again as a new device.
    let mut res = device::agent()
        .get(srv.url.join("api/devices").unwrap().as_str())
        .header("X-Requested-With", "organizer")
        .header("Cookie", &browser)
        .call()
        .unwrap();
    let list: serde_json::Value = res.body_mut().read_json().unwrap();
    let id = list
        .as_array()
        .unwrap()
        .iter()
        .find(|d| d["name"].as_str().is_some_and(|n| n.starts_with("Organizer app on ")))
        .map(|d| d["id"].as_i64().unwrap())
        .expect("the app among fede's devices");
    let res = device::agent()
        .delete(srv.url.join(&format!("api/devices/{id}")).unwrap().as_str())
        .header("X-Requested-With", "organizer")
        .header("Cookie", &browser)
        .call()
        .unwrap();
    assert!(res.status().is_success(), "revoke: {}", res.status());
    assert_eq!(remote.state(&secret).unwrap(), Status::Gone);
    assert_eq!(
        device::ensure(&srv.url, &keychain, &webview, Some(&remote)).unwrap(),
        Outcome::New
    );
    let fresh = webview.get(&srv.url).unwrap();
    assert_ne!(fresh, secret);
    assert_eq!(keychain.get(&origin).unwrap().as_deref(), Some(fresh.as_str()));
    assert_eq!(remote.state(&fresh).unwrap(), Status::Known("pending".into()));
}
