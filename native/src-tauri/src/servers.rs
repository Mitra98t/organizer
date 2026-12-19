// The Organizer servers the app knows: the one it opens and the others to switch to. Kept in servers.json in the
// app's config folder (macOS: ~/Library/Application Support/<identifier>/).
use serde::{Deserialize, Serialize};
use std::{fs, path::PathBuf, time::Duration};
use url::Url;

/// Why a server cannot be used: a code the picker page translates (ui/picker.js), and the technical detail.
#[derive(Serialize, Debug, PartialEq)]
pub struct Problem {
    pub code: &'static str,
    pub detail: String,
}

fn problem(code: &'static str, detail: impl Into<String>) -> Problem {
    Problem {
        code,
        detail: detail.into(),
    }
}

#[derive(Serialize, Deserialize, Clone, Debug)]
pub struct Server {
    pub url: String, // the base address of the UI, always ending with "/"
    #[serde(default)]
    pub version: String, // as /api/info said the last time (empty if opened without checking)
}

#[derive(Serialize, Deserialize, Default, Clone, Debug)]
pub struct Servers {
    pub current: Option<String>,
    pub list: Vec<Server>, // most recently used first
}

impl Servers {
    pub fn load(path: &PathBuf) -> Self {
        fs::read(path)
            .ok()
            .and_then(|b| serde_json::from_slice(&b).ok())
            .unwrap_or_default()
    }

    pub fn save(&self, path: &PathBuf) -> Result<(), String> {
        if let Some(dir) = path.parent() {
            fs::create_dir_all(dir).map_err(|e| e.to_string())?;
        }
        // Written aside and renamed: a crash in the middle does not leave half a file.
        let tmp = path.with_extension("json.tmp");
        fs::write(&tmp, serde_json::to_vec_pretty(self).unwrap()).map_err(|e| e.to_string())?;
        fs::rename(&tmp, path).map_err(|e| e.to_string())
    }

    /// This server becomes the current one and goes to the top of the list.
    pub fn use_server(&mut self, url: &str, version: Option<String>) {
        let old = self.list.iter().position(|s| s.url == url).map(|i| self.list.remove(i));
        let version = version.or(old.map(|s| s.version)).unwrap_or_default();
        self.list.insert(
            0,
            Server {
                url: url.to_string(),
                version,
            },
        );
        self.current = Some(url.to_string());
    }

    pub fn forget(&mut self, url: &str) {
        self.list.retain(|s| s.url != url);
        if self.current.as_deref() == Some(url) {
            self.current = None;
        }
    }
}

/// What the person typed → the base address of the UI. "organizer.example.com" means https; a path is kept
/// (a server behind a reverse proxy under /organizer/), with a final "/" since the UI asks for api/... relative to it.
pub fn normalize(input: &str) -> Result<Url, Problem> {
    let s = input.trim();
    if s.is_empty() {
        return Err(problem("empty", ""));
    }
    let with_scheme = if s.contains("://") {
        s.to_string()
    } else {
        format!("https://{s}")
    };
    let mut url = Url::parse(&with_scheme).map_err(|e| problem("invalid", e.to_string()))?;
    if !matches!(url.scheme(), "http" | "https") || url.host_str().is_none() {
        return Err(problem("scheme", url.scheme()));
    }
    if !url.username().is_empty() || url.password().is_some() {
        return Err(problem("credentials", ""));
    }
    url.set_query(None);
    url.set_fragment(None);
    // "…/index.html" or "…/#/agenda" pasted from the browser: the base is the folder.
    if !url.path().ends_with('/') {
        let path = url.path().to_string();
        let base = if path.rsplit('/').next().is_some_and(|last| last.contains('.')) {
            path[..=path.rfind('/').unwrap()].to_string()
        } else {
            format!("{path}/")
        };
        url.set_path(&base);
    }
    Ok(url)
}

/// The origin of a base address ("https://host[:port]"), what capabilities and navigation are checked against.
pub fn origin(url: &Url) -> String {
    url.origin().ascii_serialization()
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct InfoJson {
    app: Option<String>,
    version: Option<String>,
    min_app: Option<String>,
}

/// What a server says of itself.
#[derive(Debug, Clone, PartialEq)]
pub struct Info {
    pub version: String,
    /// The oldest app it works with (the Go server; None from the others): an older app asks to be updated.
    pub min_app: Option<String>,
}

/// Is an Organizer server there? GET <base>api/info, the request any client makes first, with the app's version
/// (X-Organizer-App). Blocking: call it off the main thread.
pub fn check(base: &Url) -> Result<Info, Problem> {
    let agent: ureq::Agent = ureq::Agent::config_builder()
        .timeout_global(Some(Duration::from_secs(10)))
        .http_status_as_error(false)
        .build()
        .into();
    let url = base.join("api/info").map_err(|e| problem("invalid", e.to_string()))?;
    let mut res = agent
        .get(url.as_str())
        .header("X-Requested-With", "organizer")
        .header(crate::device::APP_HEADER, crate::VERSION)
        .call()
        .map_err(|e| problem("unreachable", e.to_string()))?;
    let status = res.status().as_u16();
    if status != 200 {
        return Err(problem("not-organizer", format!("HTTP {status} on api/info")));
    }
    let info: InfoJson = res
        .body_mut()
        .read_json()
        .map_err(|_| problem("not-organizer", "api/info is not JSON"))?;
    if info.app.as_deref() != Some("organizer") {
        return Err(problem("not-organizer", format!("app: {:?}", info.app)));
    }
    Ok(Info {
        version: info.version.unwrap_or_default(),
        min_app: info.min_app,
    })
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn normalizes_addresses() {
        let n = |s: &str| normalize(s).map(|u| u.to_string());
        assert_eq!(n("organizer.example.com").unwrap(), "https://organizer.example.com/");
        assert_eq!(n(" http://192.168.1.20:8080 ").unwrap(), "http://192.168.1.20:8080/");
        assert_eq!(
            n("https://example.com/organizer").unwrap(),
            "https://example.com/organizer/"
        );
        assert_eq!(
            n("https://example.com/organizer/index.html?x=1#/agenda").unwrap(),
            "https://example.com/organizer/"
        );
        let code = |s: &str| normalize(s).unwrap_err().code;
        assert_eq!(code("ftp://example.com"), "scheme");
        assert_eq!(code("https://user:pw@example.com"), "credentials");
        assert_eq!(code("  "), "empty");
    }

    #[test]
    fn keeps_the_list_in_order() {
        let mut s = Servers::default();
        s.use_server("https://a.example/", Some("1".into()));
        s.use_server("https://b.example/", None);
        s.use_server("https://a.example/", None);
        assert_eq!(
            s.list.iter().map(|x| x.url.as_str()).collect::<Vec<_>>(),
            ["https://a.example/", "https://b.example/"]
        );
        assert_eq!(s.list[0].version, "1"); // kept when opened without checking
        s.forget("https://a.example/");
        assert_eq!(s.current, None);
        assert_eq!(s.list.len(), 1);
    }
}
