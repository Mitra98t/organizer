// This install's device secret for each server (approved devices, docs/design/DEVICES.md). A server with the feature
// on answers only the devices its people approved; the device is known by a secret the server gives in the cookie
// `dev` (HttpOnly: the page never reads it). The webview keeps that cookie like a browser, but the webview's data can
// be lost (cleared, a reinstall, a new webview profile): the device would be a new one, to approve again. So the app
// keeps the secret in the system's keychain too (service `organizer-device`, account = the server's origin; Android:
// encrypted with a key of the Android Keystore) and, before the window goes to the server (connect in lib.rs):
//   - takes the secret of the webview's cookie, or the keychain's;
//   - online, asks the server what it is (GET api/devices/state): a revoked or unknown one is forgotten;
//   - with none left, introduces itself (POST api/devices/hello, "Organizer app on macOS") and takes the new secret;
//   - puts the cookie into the webview when it is not there, and the secret into the keychain.
// The pairing page (device.html, served by the server) then shows the code to approve, as in a browser.
use serde::Deserialize;
use std::time::Duration;
use url::Url;

/// The keychain's service; the account is the server's origin.
pub const SERVICE: &str = "organizer-device";
/// The cookie's name (go/internal/devices).
pub const COOKIE: &str = "dev";
/// The app's version, sent to the server with every request of the app's own (X-Organizer-App).
pub const APP_HEADER: &str = "X-Organizer-App";
/// As long as the browsers keep a cookie (400 days); the server renews it once a day while in use.
pub const MAX_AGE_DAYS: i64 = 400;

/// What the server says of a secret.
#[derive(Debug, Clone, PartialEq)]
pub enum Status {
    /// pending, waiting or approved: the device exists, keep it.
    Known(String),
    /// none (unknown to the server) or revoked: of no use any more.
    Gone,
    /// The server has no approved devices (404: an older server, or the Node one): nothing to do.
    NoDevices,
}

/// The secret's store of this computer or phone (the keychain), by the server's origin.
pub trait Secrets {
    fn get(&self, origin: &str) -> Result<Option<String>, String>;
    fn set(&self, origin: &str, secret: &str) -> Result<(), String>;
    fn delete(&self, origin: &str) -> Result<(), String>;
    /// Whether the store already holds this secret, if possible without reading it (the desktop keychain keeps a
    /// note of what it was given: see Keychain).
    fn holds(&self, origin: &str, secret: &str) -> bool {
        self.get(origin).ok().flatten().as_deref() == Some(secret)
    }
}

/// The webview's cookie `dev` of a server.
pub trait Jar {
    fn get(&self, base: &Url) -> Option<String>;
    fn set(&self, base: &Url, secret: &str) -> Result<(), String>;
}

/// The server's two pairing requests.
pub trait Pairing {
    fn state(&self, secret: &str) -> Result<Status, String>;
    /// A new device: its secret (None: the server has no approved devices).
    fn hello(&self) -> Result<Option<String>, String>;
}

/// What ensure() did, for the log and the tests.
#[derive(Debug, PartialEq)]
pub enum Outcome {
    /// The webview already had the cookie of a device the server knows (or could not be asked).
    Kept,
    /// The cookie was put back from the keychain.
    Restored,
    /// A new device: hello gave its secret.
    New,
    /// Nothing to do: the server has no approved devices, or there is no secret and the server cannot be asked.
    Nothing,
}

/// Makes sure the webview carries this install's device cookie for the server at base. pairing: None when the
/// server is not asked (offline, "Open anyway"): then only the keychain's secret is put back.
pub fn ensure(
    base: &Url,
    secrets: &dyn Secrets,
    jar: &dyn Jar,
    pairing: Option<&dyn Pairing>,
) -> Result<Outcome, String> {
    let origin = crate::servers::origin(base);
    // The webview's cookie first: it is the one in use (the server may have renewed it). While it works the
    // keychain is not read (on macOS a read can ask the person after an update of an ad-hoc signed app): only
    // written when it does not hold this secret yet (Secrets::holds).
    let web = jar.get(base);
    if let Some(w) = &web {
        let usable = match pairing.map(|p| p.state(w)) {
            Some(Ok(Status::Gone)) => false,
            // Known, a server without devices, a server that does not answer now, or not asked (offline).
            _ => true,
        };
        if usable {
            if !secrets.holds(&origin, w) {
                secrets.set(&origin, w)?;
            }
            return Ok(Outcome::Kept);
        }
    }
    // The webview lost it (or the server forgot it): the keychain's.
    let kept = secrets.get(&origin)?;
    let Some(pairing) = pairing else {
        return Ok(match kept {
            Some(k) if web.as_ref() != Some(&k) => {
                jar.set(base, &k)?;
                Outcome::Restored
            }
            _ => Outcome::Nothing,
        });
    };
    if let Some(k) = kept {
        let gone = web.as_ref() == Some(&k) || matches!(pairing.state(&k), Ok(Status::Gone));
        if !gone {
            jar.set(base, &k)?;
            return Ok(Outcome::Restored);
        }
        secrets.delete(&origin)?;
    }
    // None left: a new device.
    let Some(secret) = pairing.hello()? else {
        return Ok(Outcome::Nothing);
    };
    jar.set(base, &secret)?;
    secrets.set(&origin, &secret)?;
    Ok(Outcome::New)
}

// ---------- the server's requests ----------

/// The pairing requests to one server, from Rust (with the app's version in X-Organizer-App).
pub struct Remote {
    pub base: Url,
    pub name: String,
    pub platform: String,
}

#[derive(Deserialize)]
struct State {
    status: String,
}

pub fn agent() -> ureq::Agent {
    ureq::Agent::config_builder()
        .timeout_global(Some(Duration::from_secs(10)))
        .http_status_as_error(false)
        .build()
        .into()
}

impl Remote {
    /// "Organizer app on macOS", platform as the server names them (macos, linux, windows, android, ios).
    pub fn new(base: &Url) -> Self {
        let platform = std::env::consts::OS;
        let os = match platform {
            "macos" => "macOS",
            "ios" => "iOS",
            "linux" => "Linux",
            "windows" => "Windows",
            "android" => "Android",
            other => other,
        };
        Remote {
            base: base.clone(),
            name: format!("Organizer app on {os}"),
            platform: platform.to_string(),
        }
    }

    fn url(&self, path: &str) -> Result<Url, String> {
        self.base.join(path).map_err(|e| e.to_string())
    }
}

impl Pairing for Remote {
    fn state(&self, secret: &str) -> Result<Status, String> {
        let mut res = agent()
            .get(self.url("api/devices/state")?.as_str())
            .header("X-Requested-With", "organizer")
            .header(APP_HEADER, crate::VERSION)
            .header("Cookie", format!("{COOKIE}={secret}"))
            .call()
            .map_err(|e| e.to_string())?;
        match res.status().as_u16() {
            200 => {}
            404 => return Ok(Status::NoDevices),
            s => return Err(format!("HTTP {s} on api/devices/state")),
        }
        let st: State = res.body_mut().read_json().map_err(|e| e.to_string())?;
        Ok(match st.status.as_str() {
            "none" | "revoked" => Status::Gone,
            _ => Status::Known(st.status),
        })
    }

    fn hello(&self) -> Result<Option<String>, String> {
        let res = agent()
            .post(self.url("api/devices/hello")?.as_str())
            .header("X-Requested-With", "organizer")
            .header(APP_HEADER, crate::VERSION)
            .send_json(serde_json::json!({ "name": self.name, "platform": self.platform }))
            .map_err(|e| e.to_string())?;
        match res.status().as_u16() {
            200 => {}
            404 => return Ok(None),
            s => return Err(format!("HTTP {s} on api/devices/hello")),
        }
        let secret = res
            .headers()
            .get_all("set-cookie")
            .iter()
            .filter_map(|v| v.to_str().ok())
            .find_map(cookie_value);
        secret
            .map(Some)
            .ok_or_else(|| "hello gave no device cookie".to_string())
    }
}

/// The secret in a Set-Cookie header of the device cookie ("dev=SECRET; Path=/; HttpOnly…"), if it is that one.
pub fn cookie_value(set_cookie: &str) -> Option<String> {
    let first = set_cookie.split(';').next()?.trim();
    let (name, value) = first.split_once('=')?;
    (name.trim() == COOKIE && !value.trim().is_empty()).then(|| value.trim().to_string())
}

/// The cookie as the server would set it (go/internal/devices Cookie): host-only (no Domain attribute in
/// Set-Cookie: the webviews' stores take the bare host for that), Path /, HttpOnly, SameSite=Strict, Secure on https,
/// 400 days.
#[cfg(desktop)]
pub fn cookie_for(base: &Url, secret: &str) -> cookie::Cookie<'static> {
    let c = cookie::Cookie::build((COOKIE, secret.to_string()))
        .domain(base.host_str().unwrap_or_default().to_string())
        .path("/")
        .http_only(true)
        .same_site(cookie::SameSite::Strict)
        .max_age(cookie::time::Duration::days(MAX_AGE_DAYS));
    // Secure only when it is: never secure(false), which WebKit's cookie store reads as Secure (wry passes the key
    // NSHTTPCookieSecure with "FALSE", and its mere presence makes the cookie secure), so an http:// server on the
    // local network would never get it.
    if base.scheme() == "https" {
        c.secure(true).build()
    } else {
        c.build()
    }
}

/// The same as a Set-Cookie line, for the stores that take one (Android's CookieManager).
pub fn set_cookie_line(base: &Url, secret: &str) -> String {
    let secure = if base.scheme() == "https" { "; Secure" } else { "" };
    format!(
        "{COOKIE}={secret}; Path=/; HttpOnly; SameSite=Strict; Max-Age={}{secure}",
        MAX_AGE_DAYS * 24 * 3600
    )
}

// ---------- the keychain (desktop) ----------

/// macOS Keychain, Secret Service on Linux, Windows Credential Manager. Next to it, in marks (devices.json in the
/// app's config folder), the SHA-256 of what each entry holds, so the app knows the keychain is up to date without
/// reading it: on macOS a read (or an update of an entry) can ask the person once the app's signature changed, which
/// for an ad-hoc signed app is after every update. So the keychain is read only when the webview lost its cookie.
#[cfg(desktop)]
pub struct Keychain {
    pub service: String,
    pub marks: std::path::PathBuf,
}

#[cfg(desktop)]
impl Keychain {
    pub fn new(marks: std::path::PathBuf) -> Self {
        Keychain {
            service: SERVICE.to_string(),
            marks,
        }
    }

    fn entry(&self, origin: &str) -> Result<keyring::Entry, String> {
        keyring::Entry::new(&self.service, origin).map_err(|e| e.to_string())
    }

    fn read_marks(&self) -> std::collections::BTreeMap<String, String> {
        std::fs::read(&self.marks)
            .ok()
            .and_then(|b| serde_json::from_slice(&b).ok())
            .unwrap_or_default()
    }

    fn mark(&self, origin: &str, secret: Option<&str>) {
        let mut m = self.read_marks();
        match secret {
            Some(s) => m.insert(origin.to_string(), digest(s)),
            None => m.remove(origin),
        };
        if let Some(dir) = self.marks.parent() {
            let _ = std::fs::create_dir_all(dir);
        }
        // Written aside and renamed, like servers.json. A lost note only costs one write to the keychain.
        let tmp = self.marks.with_extension("json.tmp");
        if std::fs::write(&tmp, serde_json::to_vec_pretty(&m).unwrap()).is_ok() {
            let _ = std::fs::rename(&tmp, &self.marks);
        }
    }
}

#[cfg(desktop)]
fn digest(secret: &str) -> String {
    use sha2::Digest;
    sha2::Sha256::digest(secret.as_bytes())
        .iter()
        .map(|b| format!("{b:02x}"))
        .collect()
}

#[cfg(desktop)]
impl Secrets for Keychain {
    fn get(&self, origin: &str) -> Result<Option<String>, String> {
        match self.entry(origin)?.get_password() {
            Ok(s) => Ok(Some(s)),
            Err(keyring::Error::NoEntry) => Ok(None),
            Err(e) => Err(e.to_string()),
        }
    }

    fn set(&self, origin: &str, secret: &str) -> Result<(), String> {
        self.entry(origin)?.set_password(secret).map_err(|e| e.to_string())?;
        self.mark(origin, Some(secret));
        Ok(())
    }

    fn delete(&self, origin: &str) -> Result<(), String> {
        match self.entry(origin)?.delete_credential() {
            Ok(()) | Err(keyring::Error::NoEntry) => {}
            Err(e) => return Err(e.to_string()),
        }
        self.mark(origin, None);
        Ok(())
    }

    fn holds(&self, origin: &str, secret: &str) -> bool {
        self.read_marks().get(origin) == Some(&digest(secret))
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::{cell::RefCell, collections::HashMap};

    #[derive(Default)]
    struct FakeSecrets(RefCell<HashMap<String, String>>);
    impl Secrets for FakeSecrets {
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
    struct FakeJar(RefCell<Option<String>>);
    impl Jar for FakeJar {
        fn get(&self, _: &Url) -> Option<String> {
            self.0.borrow().clone()
        }
        fn set(&self, _: &Url, s: &str) -> Result<(), String> {
            *self.0.borrow_mut() = Some(s.into());
            Ok(())
        }
    }

    /// A server that knows some secrets (status by secret), gives "new-N" to hello and counts the requests.
    struct FakeServer {
        known: HashMap<&'static str, Status>,
        down: bool,
        hellos: RefCell<usize>,
        asked: RefCell<Vec<String>>,
    }
    impl FakeServer {
        fn new(known: &[(&'static str, Status)]) -> Self {
            FakeServer {
                known: known.iter().cloned().collect(),
                down: false,
                hellos: RefCell::new(0),
                asked: RefCell::new(vec![]),
            }
        }
    }
    impl Pairing for FakeServer {
        fn state(&self, s: &str) -> Result<Status, String> {
            self.asked.borrow_mut().push(s.into());
            if self.down {
                return Err("connection refused".into());
            }
            Ok(self.known.get(s).cloned().unwrap_or(Status::Gone))
        }
        fn hello(&self) -> Result<Option<String>, String> {
            *self.hellos.borrow_mut() += 1;
            Ok(Some(format!("new-{}", self.hellos.borrow())))
        }
    }

    const ORIGIN: &str = "https://organizer.example.com";
    fn base() -> Url {
        Url::parse("https://organizer.example.com/").unwrap()
    }
    fn approved() -> Status {
        Status::Known("approved".into())
    }

    #[test]
    fn a_first_start_says_hello_and_keeps_the_secret() {
        let (k, j, s) = (FakeSecrets::default(), FakeJar::default(), FakeServer::new(&[]));
        assert_eq!(ensure(&base(), &k, &j, Some(&s)).unwrap(), Outcome::New);
        assert_eq!(j.get(&base()).as_deref(), Some("new-1"));
        assert_eq!(k.get(ORIGIN).unwrap().as_deref(), Some("new-1"));
        // Next start: the same device, no new hello.
        let s = FakeServer::new(&[("new-1", Status::Known("pending".into()))]);
        assert_eq!(ensure(&base(), &k, &j, Some(&s)).unwrap(), Outcome::Kept);
        assert_eq!(*s.hellos.borrow(), 0);
    }

    #[test]
    fn a_lost_cookie_comes_back_from_the_keychain() {
        let (k, j, s) = (
            FakeSecrets::default(),
            FakeJar::default(),
            FakeServer::new(&[("abc", approved())]),
        );
        k.set(ORIGIN, "abc").unwrap();
        assert_eq!(ensure(&base(), &k, &j, Some(&s)).unwrap(), Outcome::Restored);
        assert_eq!(j.get(&base()).as_deref(), Some("abc"));
        assert_eq!(*s.hellos.borrow(), 0);
        // Offline too, without asking.
        let j = FakeJar::default();
        assert_eq!(ensure(&base(), &k, &j, None).unwrap(), Outcome::Restored);
        assert_eq!(j.get(&base()).as_deref(), Some("abc"));
    }

    #[test]
    fn a_revoked_device_starts_again() {
        let (k, j) = (FakeSecrets::default(), FakeJar::default());
        k.set(ORIGIN, "old").unwrap();
        j.set(&base(), "old").unwrap();
        let s = FakeServer::new(&[("old", Status::Gone)]);
        assert_eq!(ensure(&base(), &k, &j, Some(&s)).unwrap(), Outcome::New);
        assert_eq!(k.get(ORIGIN).unwrap().as_deref(), Some("new-1"));
        assert_eq!(j.get(&base()).as_deref(), Some("new-1"));
    }

    #[test]
    fn the_webviews_cookie_wins_and_is_kept() {
        // The page paired by itself (device.js said hello): its cookie goes into the keychain.
        let (k, j, s) = (
            FakeSecrets::default(),
            FakeJar::default(),
            FakeServer::new(&[("web", approved())]),
        );
        j.set(&base(), "web").unwrap();
        k.set(ORIGIN, "stale").unwrap();
        assert_eq!(ensure(&base(), &k, &j, Some(&s)).unwrap(), Outcome::Kept);
        assert_eq!(k.get(ORIGIN).unwrap().as_deref(), Some("web"));
        assert_eq!(*s.asked.borrow(), ["web"]);
        // A webview cookie the server forgot, a keychain one it knows: the keychain's.
        let s = FakeServer::new(&[("kept", approved())]);
        k.set(ORIGIN, "kept").unwrap();
        assert_eq!(ensure(&base(), &k, &j, Some(&s)).unwrap(), Outcome::Restored);
        assert_eq!(j.get(&base()).as_deref(), Some("kept"));
    }

    #[test]
    fn a_server_down_or_without_devices_changes_nothing() {
        let (k, j) = (FakeSecrets::default(), FakeJar::default());
        k.set(ORIGIN, "abc").unwrap();
        let mut s = FakeServer::new(&[]);
        s.down = true;
        assert_eq!(ensure(&base(), &k, &j, Some(&s)).unwrap(), Outcome::Restored);
        assert_eq!(k.get(ORIGIN).unwrap().as_deref(), Some("abc")); // not deleted for a failed request
        let s = FakeServer::new(&[("abc", Status::NoDevices)]);
        assert_eq!(ensure(&base(), &k, &j, Some(&s)).unwrap(), Outcome::Kept);
        assert_eq!(*s.hellos.borrow(), 0);
    }

    #[test]
    fn reads_the_device_cookie() {
        assert_eq!(
            cookie_value("dev=Ab_9-x; Path=/; HttpOnly; SameSite=Strict; Max-Age=34560000").as_deref(),
            Some("Ab_9-x")
        );
        assert_eq!(cookie_value("sid=xyz; Path=/"), None);
        assert_eq!(cookie_value("dev=; Max-Age=0"), None);
        let b = Url::parse("http://192.168.1.20:8080/").unwrap();
        assert!(!set_cookie_line(&b, "s").contains("Secure"));
        assert!(set_cookie_line(&base(), "s").ends_with("; Secure"));
    }

    #[cfg(desktop)]
    #[test]
    fn the_cookie_is_host_only_and_strict() {
        let c = cookie_for(&Url::parse("https://organizer.example.com/organizer/").unwrap(), "s");
        assert_eq!(c.domain(), Some("organizer.example.com"));
        assert_eq!(c.path(), Some("/"));
        assert_eq!(c.http_only(), Some(true));
        assert_eq!(c.secure(), Some(true));
        assert_eq!(c.same_site(), Some(cookie::SameSite::Strict));
        assert_eq!(c.max_age(), Some(cookie::time::Duration::days(400)));
        // http:// on the local network: no Secure attribute at all (not even "false", see cookie_for).
        let c = cookie_for(&Url::parse("http://192.168.1.20:8080/").unwrap(), "s");
        assert_eq!(c.secure(), None);
        assert_eq!(c.domain(), Some("192.168.1.20"));
    }

    /// The webview keeps working with its cookie: the keychain is written once, then never read again.
    #[test]
    fn the_keychain_is_read_only_when_the_cookie_is_lost() {
        #[derive(Default)]
        struct Counting(FakeSecrets, RefCell<usize>);
        impl Secrets for Counting {
            fn get(&self, o: &str) -> Result<Option<String>, String> {
                *self.1.borrow_mut() += 1;
                self.0.get(o)
            }
            fn set(&self, o: &str, s: &str) -> Result<(), String> {
                self.0.set(o, s)
            }
            fn delete(&self, o: &str) -> Result<(), String> {
                self.0.delete(o)
            }
            fn holds(&self, o: &str, s: &str) -> bool {
                self.0 .0.borrow().get(o).map(String::as_str) == Some(s)
            }
        }
        let (k, j) = (Counting::default(), FakeJar::default());
        j.set(&base(), "web").unwrap();
        let s = FakeServer::new(&[("web", approved())]);
        for _ in 0..3 {
            assert_eq!(ensure(&base(), &k, &j, Some(&s)).unwrap(), Outcome::Kept);
            assert_eq!(ensure(&base(), &k, &j, None).unwrap(), Outcome::Kept);
        }
        assert_eq!(*k.1.borrow(), 0);
        assert_eq!(k.0.get(ORIGIN).unwrap().as_deref(), Some("web"));
    }

    /// The real keychain of this computer, with a test service of its own (created, read and deleted by this
    /// process, so the system does not ask): only when asked, `cargo test --lib -- --ignored keychain`.
    #[cfg(desktop)]
    #[test]
    #[ignore]
    fn keeps_the_device_secret_in_the_keychain() {
        let dir = std::env::temp_dir().join(format!("organizer-device-{}", std::process::id()));
        let k = Keychain {
            service: format!("organizer-device-test-{}", std::process::id()),
            marks: dir.join("devices.json"),
        };
        let origin = "https://organizer.example.com";
        assert_eq!(k.get(origin).unwrap(), None);
        k.set(origin, "s3cret").unwrap();
        assert!(k.holds(origin, "s3cret") && !k.holds(origin, "other"));
        assert_eq!(k.get(origin).unwrap().as_deref(), Some("s3cret"));
        k.delete(origin).unwrap();
        assert_eq!(k.get(origin).unwrap(), None);
        assert!(!k.holds(origin, "s3cret"));
        let _ = std::fs::remove_dir_all(&dir);
    }
}
