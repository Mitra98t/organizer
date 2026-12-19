// The files of a connected folder, as this computer gives them to Organizer: the answers to the server's requests
// (go/internal/folders/PROTOCOL.md). A port of the CLI of 0.35 (its foldershare.js), with the same rules, so a folder
// served by the app or by that CLI shows and accepts the same things. computer.rs carries the requests and the answers.
//
// What leaves this computer is decided here, whatever the server asks: only what is really inside the folder (links
// followed and checked), no hidden nor system files, and no request can overwrite, rename or delete anything. A new
// file never takes a name already there. A folder connected read only refuses to write.
//
// Everything here is blocking (a file server answers slowly): computer.rs calls it off the async threads.
use crate::folders::hidden;
use serde::{Deserialize, Serialize};
use serde_json::{json, Map, Value};
use std::{
    cmp::Ordering,
    fs,
    io::{self, Read, Seek, SeekFrom},
    path::{Path, PathBuf},
    sync::{
        atomic::{AtomicUsize, Ordering as AtomicOrdering},
        Mutex,
    },
    thread,
    time::{Duration, Instant, SystemTime, UNIX_EPOCH},
};
use unicode_normalization::{char::is_combining_mark, UnicodeNormalization};

/// Entries of one folder in an answer.
pub const MAX_LIST: usize = 3000;
pub const FIND_MAX: usize = 200;
/// A search stops here, under the 25 s the server waits for an answer.
pub const FIND_TIME: Duration = Duration::from_secs(18);
/// The server asks a file in pieces of 4 MiB (and takes at most 4 MiB + 64 KiB as an answer).
pub const MAX_READ: u64 = 4 * 1024 * 1024;
/// How many questions to the file system at once: on a file server each one is a round trip.
const AT_ONCE: usize = 16;

/// A folder of this computer connected to Organizer. The path never leaves the computer: the server knows the
/// folder by its id, in its workspace.
#[derive(Serialize, Deserialize, Clone, Debug, PartialEq)]
pub struct Folder {
    pub id: i64,
    pub name: String,
    pub path: PathBuf,
    pub write: bool,
    /// On another disk than the home when it was connected (a mounted file server, an external disk): if it is on
    /// the home's disk later, the disk is gone and what is left is the empty mount point.
    #[serde(default)]
    pub mounted: bool,
    pub workspace: i64,
}

/// A refusal: the word the server turns into a message in the person's language (PROTOCOL.md, "Problems"), never a
/// text of the computer's own. detail is for this computer's log only.
#[derive(Debug, Clone, PartialEq)]
pub struct Problem {
    pub code: &'static str,
    pub detail: String,
}

pub fn problem(code: &'static str) -> Problem {
    Problem {
        code,
        detail: String::new(),
    }
}

impl From<io::Error> for Problem {
    fn from(e: io::Error) -> Self {
        Problem {
            code: code_of(&e),
            detail: e.to_string(),
        }
    }
}

/// The CLI's CODES: ENOENT, EACCES/EPERM, ENOTDIR, EISDIR, EROFS, ENOSPC/EDQUOT; anything else is "failed".
pub fn code_of(e: &io::Error) -> &'static str {
    use io::ErrorKind::*;
    match e.kind() {
        NotFound => "missing",
        PermissionDenied => "denied",
        NotADirectory => "notdir",
        IsADirectory => "notfile",
        ReadOnlyFilesystem => "readonly",
        StorageFull | QuotaExceeded => "full",
        _ => "failed",
    }
}

/// What a request is answered with: an object (JSON) or the bytes of a piece of a file.
#[derive(Debug)]
pub enum Answer {
    Json(Value),
    Bytes(Vec<u8>),
}

// ---------- where things are ----------

fn home() -> Option<PathBuf> {
    #[allow(deprecated)] // fine on every system this app runs on (deprecated only for old Windows shells)
    std::env::home_dir()
}

/// The disk a path is on (unix). Windows has no such number in std: there a file server is a drive letter or a
/// \\server\share path, and an unmounted one is simply missing (→ "unmounted" all the same).
#[cfg(unix)]
fn device(p: &Path) -> io::Result<Option<u64>> {
    use std::os::unix::fs::MetadataExt;
    Ok(Some(fs::metadata(p)?.dev()))
}

#[cfg(not(unix))]
fn device(_: &Path) -> io::Result<Option<u64>> {
    Ok(None)
}

/// On another disk than the home: a mounted file server, an external disk (remembered when a folder is connected).
pub fn is_mounted(dir: &Path) -> bool {
    match (device(dir), home().map(|h| device(&h))) {
        (Ok(Some(d)), Some(Ok(Some(h)))) => d != h,
        _ => false,
    }
}

/// The root, the home, or a folder that contains the home: never connected whole.
pub fn too_much(real: &Path) -> bool {
    real.parent().is_none() || home().is_some_and(|h| h.starts_with(real))
}

fn root_of(f: &Folder) -> Result<PathBuf, Problem> {
    let root = fs::canonicalize(&f.path).map_err(|e| {
        if e.kind() == io::ErrorKind::NotFound {
            Problem {
                code: "unmounted",
                detail: e.to_string(),
            }
        } else {
            e.into()
        }
    })?;
    if f.mounted && !is_mounted(&root) {
        return Err(problem("unmounted"));
    }
    Ok(root)
}

/// Component by component: "/a/bc" is not inside "/a/b".
fn inside(root: &Path, p: &Path) -> bool {
    p.starts_with(root)
}

/// The real path of something in the folder: never outside it, also through a link; nothing hidden on the way.
/// Returns (the folder's real path, the thing's real path).
pub fn locate(f: &Folder, rel: &str) -> Result<(PathBuf, PathBuf), Problem> {
    let root = root_of(f)?;
    let parts: Vec<&str> = rel.split('/').filter(|x| !x.is_empty()).collect();
    // Windows: "\" separates too, and "C:" would start another path (the server never sends them: checked anyway).
    let foreign = |x: &str| cfg!(windows) && (x.contains('\\') || x.contains(':'));
    if parts
        .iter()
        .any(|x| *x == ".." || x.contains('\0') || hidden(x) || foreign(x))
    {
        return Err(problem("missing"));
    }
    let real = fs::canonicalize(parts.iter().fold(root.clone(), |p, x| p.join(x)))?;
    if !inside(&root, &real) {
        return Err(problem("missing"));
    }
    Ok((root, real))
}

// ---------- entries ----------

/// Milliseconds since 1970, rounded like JavaScript's Math.round (the server compares them with what it was told).
fn millis(t: io::Result<SystemTime>) -> Option<f64> {
    let ms = match t.ok()?.duration_since(UNIX_EPOCH) {
        Ok(d) => d.as_secs_f64() * 1e3,
        Err(e) => -(e.duration().as_secs_f64() * 1e3),
    };
    Some((ms + 0.5).floor())
}

fn mtime(md: &fs::Metadata) -> f64 {
    millis(md.modified()).unwrap_or(0.0)
}

/// {name, dir, size (files only), mtime, created (only when the file system keeps it)}.
fn entry(name: &str, md: &fs::Metadata) -> Map<String, Value> {
    let mut e = Map::new();
    e.insert("name".into(), name.into());
    e.insert("dir".into(), md.is_dir().into());
    if !md.is_dir() {
        e.insert("size".into(), md.len().into());
    }
    e.insert("mtime".into(), json!(mtime(md) as i64));
    if let Some(c) = millis(md.created()).filter(|c| *c > 0.0) {
        e.insert("created".into(), json!(c as i64)); // not every file server keeps it
    }
    e
}

/// f over the items, a few at a time (AT_ONCE threads), the results in the items' order.
fn par_map<T: Sync, R: Send>(items: &[T], f: impl Fn(&T) -> R + Sync) -> Vec<R> {
    if items.len() < 2 {
        return items.iter().map(&f).collect();
    }
    let next = AtomicUsize::new(0);
    let slots: Vec<Mutex<Option<R>>> = items.iter().map(|_| Mutex::new(None)).collect();
    thread::scope(|s| {
        for _ in 0..AT_ONCE.min(items.len()) {
            s.spawn(|| loop {
                let i = next.fetch_add(1, AtomicOrdering::Relaxed);
                let Some(item) = items.get(i) else { break };
                let r = f(item);
                *slots[i].lock().unwrap() = Some(r);
            });
        }
    });
    slots
        .into_iter()
        .map(|m| m.into_inner().unwrap().expect("every item is done"))
        .collect()
}

/// The order of the names as the CLI gives it (localeCompare with numeric: true), near enough: case and accents
/// matter only to break ties, digits compare as numbers ("v2" before "v10"), punctuation before digits before
/// letters.
pub fn natural(a: &str, b: &str) -> Ordering {
    fn chunks(s: &str) -> Vec<(bool, String)> {
        let mut out: Vec<(bool, String)> = vec![];
        for c in s.chars() {
            let digit = c.is_ascii_digit();
            match out.last_mut() {
                Some((d, text)) if *d == digit => text.push(c),
                _ => out.push((digit, c.to_string())),
            }
        }
        out
    }
    // The letters without accents nor case ("è" sorts with "e").
    fn primary(s: &str) -> String {
        s.nfd()
            .filter(|c| !is_combining_mark(*c))
            .flat_map(char::to_lowercase)
            .collect()
    }
    let class = |s: &str| match s.chars().next() {
        Some(c) if c.is_ascii_digit() => 1,
        Some(c) if c.is_alphanumeric() => 2,
        _ => 0,
    };
    let (ca, cb) = (chunks(a), chunks(b));
    for (x, y) in ca.iter().zip(cb.iter()) {
        let o = match (x.0, y.0) {
            (true, true) => {
                let (u, v) = (x.1.trim_start_matches('0'), y.1.trim_start_matches('0'));
                u.len().cmp(&v.len()).then_with(|| u.cmp(v))
            }
            (false, false) => primary(&x.1).cmp(&primary(&y.1)),
            _ => class(&x.1).cmp(&class(&y.1)),
        };
        if o != Ordering::Equal {
            return o;
        }
    }
    ca.len().cmp(&cb.len()).then_with(|| a.cmp(b))
}

/// What is in a folder, with sizes and dates: folders first, then by name. Links that lead out of the folder, hidden
/// and system files, and what is neither a file nor a folder are left out.
pub fn listing(root: &Path, dir: &Path) -> Result<Value, Problem> {
    let mut names: Vec<String> = fs::read_dir(dir)?
        .filter_map(Result::ok)
        // A name that is not UTF-8 could not be asked for again (it travels as JSON text).
        .filter_map(|e| e.file_name().into_string().ok())
        .filter(|n| !hidden(n))
        .collect();
    let cut = names.len() > MAX_LIST;
    names.truncate(MAX_LIST);
    let found = par_map(&names, |name| {
        let p = dir.join(name);
        let l = fs::symlink_metadata(&p).ok()?;
        let md = if l.file_type().is_symlink() {
            if !inside(root, &fs::canonicalize(&p).ok()?) {
                return None;
            }
            fs::metadata(&p).ok()? // gone meanwhile, or a link to nowhere
        } else {
            l
        };
        (md.is_dir() || md.is_file()).then(|| (name.clone(), md))
    });
    let mut found: Vec<_> = found.into_iter().flatten().collect();
    found.sort_by(|(a, x), (b, y)| y.is_dir().cmp(&x.is_dir()).then_with(|| natural(a, b)));
    let entries: Vec<Value> = found.iter().map(|(n, md)| Value::Object(entry(n, md))).collect();
    Ok(json!({ "entries": entries, "cut": cut }))
}

fn norm(s: &str) -> String {
    s.nfc().collect::<String>().to_lowercase()
}

/// By name, level by level, within FIND_TIME: the names that contain every word of q (case and Unicode form
/// ignored: a file server may give names decomposed). Links are not followed (they could go round in circles).
pub fn find(start: &Path, rel: &str, q: &str) -> Value {
    let words: Vec<String> = norm(q).split_whitespace().map(String::from).collect();
    let until = Instant::now() + FIND_TIME;
    let mut entries: Vec<Value> = vec![];
    let mut cut = false;
    let mut level = vec![(start.to_path_buf(), rel.to_string())];
    while !level.is_empty() && !cut {
        let mut next = vec![];
        for batch in level.chunks(8) {
            if cut {
                break;
            }
            let lists = par_map(batch, |(dir, at)| {
                let Ok(list) = fs::read_dir(dir) else { return vec![] };
                list.filter_map(Result::ok)
                    .filter_map(|d| {
                        let name = d.file_name().into_string().ok()?;
                        let ft = d.file_type().ok()?; // not followed: a link is neither a file nor a folder here
                        (!hidden(&name) && (ft.is_dir() || ft.is_file())).then(|| {
                            let at = if at.is_empty() {
                                name.clone()
                            } else {
                                format!("{at}/{name}")
                            };
                            (name, ft.is_dir(), d.path(), at)
                        })
                    })
                    .collect::<Vec<_>>()
            });
            for (name, is_dir, p, at) in lists.into_iter().flatten() {
                if is_dir {
                    next.push((p.clone(), at.clone()));
                }
                let n = norm(&name);
                if !words.iter().all(|w| n.contains(w.as_str())) {
                    continue;
                }
                if entries.len() >= FIND_MAX {
                    cut = true;
                    break;
                }
                if let Ok(md) = fs::metadata(&p) {
                    let mut e = entry(&name, &md);
                    e.insert("path".into(), at.into());
                    entries.push(Value::Object(e));
                }
            }
            if Instant::now() > until {
                cut = true;
            }
        }
        level = next;
    }
    json!({ "entries": entries, "cut": cut })
}

/// The bytes [offset, offset+length) of a file whose size and mtime must still be those given ("changed"
/// otherwise: the pieces of one download must come from one version of the file).
pub fn read(real: &Path, offset: f64, length: f64, size: f64, mtime_ms: f64) -> Result<Vec<u8>, Problem> {
    // Before opening: on Windows a folder cannot even be opened, and its error would read "denied".
    if fs::metadata(real)?.is_dir() {
        return Err(problem("notfile"));
    }
    let mut h = fs::File::open(real)?;
    let md = h.metadata()?;
    if !md.is_file() {
        return Err(problem("notfile"));
    }
    if md.len() as f64 != size || mtime(&md) != mtime_ms {
        return Err(problem("changed"));
    }
    let offset = if offset.is_finite() && offset > 0.0 {
        offset
    } else {
        0.0
    };
    let want = length.min(MAX_READ as f64).min(size - offset).max(0.0);
    let mut buf = vec![0u8; if want.is_finite() { want as usize } else { 0 }];
    h.seek(SeekFrom::Start(offset as u64))?;
    let mut n = 0;
    while n < buf.len() {
        match h.read(&mut buf[n..]) {
            Ok(0) => return Err(problem("changed")), // shorter than it said
            Ok(k) => n += k,
            Err(e) if e.kind() == io::ErrorKind::Interrupted => {}
            Err(e) => return Err(e.into()),
        }
    }
    Ok(buf)
}

/// A name for a new file or folder: one name, nothing hidden. On Windows ":" would write into a stream of a file
/// already there (an alternate data stream): that is changing it.
pub fn bad_name(n: &str) -> bool {
    n.is_empty() || n.contains(['\\', '/', '\0']) || (cfg!(windows) && n.contains(':')) || hidden(n)
}

/// Node's path.extname for a name that does not start with a dot: from the last dot ("a.tar.gz" → ".gz").
pub fn extname(name: &str) -> &str {
    match name.rfind('.') {
        Some(i) if i > 0 => &name[i..],
        _ => "",
    }
}

/// The name a new file takes the n-th time: "name.ext", "name (2).ext", "name (3).ext"…
pub fn numbered(name: &str, n: u32) -> String {
    if n == 1 {
        return name.to_string();
    }
    let ext = extname(name);
    format!("{} ({n}){ext}", &name[..name.len() - ext.len()])
}

/// A new file in dir, created only if nothing has that name (O_EXCL: also against another program writing there at
/// the same moment); otherwise the next number. The open file and the name it got.
pub fn create_new(dir: &Path, name: &str) -> Result<(fs::File, String), Problem> {
    if bad_name(name) {
        return Err(problem("failed"));
    }
    for n in 1.. {
        let try_name = numbered(name, n);
        match fs::OpenOptions::new()
            .write(true)
            .create_new(true)
            .open(dir.join(&try_name))
        {
            Ok(f) => return Ok((f, try_name)),
            Err(e) if e.kind() == io::ErrorKind::AlreadyExists && n <= 200 => {}
            Err(e) => return Err(e.into()),
        }
    }
    unreachable!()
}

/// A new folder in dir; one already there with that name is fine (it is used as it is).
pub fn mkdir(dir: &Path, name: &str) -> Result<(), Problem> {
    if bad_name(name) {
        return Err(problem("failed"));
    }
    let p = dir.join(name);
    match fs::create_dir(&p) {
        Ok(()) => Ok(()),
        Err(e) if e.kind() == io::ErrorKind::AlreadyExists && p.is_dir() => Ok(()),
        Err(e) => Err(e.into()),
    }
}

// ---------- the requests ----------

fn text<'a>(job: &'a Value, k: &str) -> &'a str {
    job.get(k).and_then(Value::as_str).unwrap_or("")
}

/// A number of the request (JSON numbers, or text as JavaScript's + would take it); NaN when missing.
fn num(job: &Value, k: &str) -> f64 {
    match job.get(k) {
        Some(Value::Number(n)) => n.as_f64().unwrap_or(f64::NAN),
        Some(Value::String(s)) => s.trim().parse().unwrap_or(f64::NAN),
        _ => f64::NAN,
    }
}

/// path/name inside the folder, as the answer of write and mkdir gives it.
fn join(job: &Value, name: &str) -> String {
    text(job, "path")
        .split('/')
        .filter(|x| !x.is_empty())
        .chain([name])
        .collect::<Vec<_>>()
        .join("/")
}

/// A folder to write into: checked, writable, a folder.
fn target(f: &Folder, job: &Value) -> Result<PathBuf, Problem> {
    let (_, real) = locate(f, text(job, "path"))?;
    if !f.write {
        return Err(problem("readonly"));
    }
    if !fs::metadata(&real)?.is_dir() {
        return Err(problem("notdir"));
    }
    Ok(real)
}

/// One request, except write (its bytes come from the network: prepare_write): ls, stat, find, read, mkdir.
pub fn answer(f: &Folder, job: &Value) -> Result<Answer, Problem> {
    let op = text(job, "op");
    if op == "mkdir" {
        let dir = target(f, job)?;
        let name = text(job, "name");
        mkdir(&dir, name)?;
        return Ok(Answer::Json(json!({ "path": join(job, name) })));
    }
    let (root, real) = locate(f, text(job, "path"))?;
    match op {
        "ls" => {
            if !fs::metadata(&real)?.is_dir() {
                return Err(problem("notdir"));
            }
            listing(&root, &real).map(Answer::Json)
        }
        "stat" => {
            let name = real
                .file_name()
                .map(|n| n.to_string_lossy().into_owned())
                .unwrap_or_default();
            Ok(Answer::Json(Value::Object(entry(&name, &fs::metadata(&real)?))))
        }
        "find" => Ok(Answer::Json(find(&real, text(job, "path"), text(job, "q")))),
        "read" => {
            let length = num(job, "length");
            read(
                &real,
                num(job, "offset"),
                if length.is_nan() { 0.0 } else { length },
                num(job, "size"),
                num(job, "mtime"),
            )
            .map(Answer::Bytes)
        }
        _ => Err(problem("failed")),
    }
}

/// A write, before its bytes: the new file, created empty (never over another one). (the open file, its path on the
/// disk, its path in the folder for the answer, the size expected).
pub fn prepare_write(f: &Folder, job: &Value) -> Result<(fs::File, PathBuf, String, u64), Problem> {
    let dir = target(f, job)?;
    let size = num(job, "size");
    let (file, name) = create_new(&dir, text(job, "name"))?;
    let size = if size.is_finite() && size >= 0.0 {
        size as u64
    } else {
        u64::MAX
    };
    Ok((file, dir.join(&name), join(job, &name), size))
}

#[cfg(test)]
mod tests {
    use super::*;

    /// A folder like a small file server, in the temporary folder, removed at the end.
    struct Nas {
        dir: PathBuf,
        folder: Folder,
    }

    impl Nas {
        fn new(tag: &str) -> Nas {
            let dir = std::env::temp_dir().join(format!("organizer-share-{tag}-{}", std::process::id()));
            let _ = fs::remove_dir_all(&dir);
            let nas = dir.join("nas");
            fs::create_dir_all(nas.join("Boards/Relè; rev B")).unwrap();
            fs::write(nas.join("Boards/note one.txt"), "hello").unwrap();
            fs::write(nas.join("Boards/Relè; rev B/relay-datasheet.pdf"), "%PDF-1.4 fake").unwrap();
            fs::write(nas.join("empty.txt"), "").unwrap();
            fs::write(nas.join(".secret"), "no").unwrap();
            fs::write(nas.join("Thumbs.db"), "no").unwrap();
            fs::write(dir.join("outside.txt"), "outside").unwrap();
            #[cfg(unix)]
            {
                std::os::unix::fs::symlink(dir.join("outside.txt"), nas.join("escape.txt")).unwrap();
                std::os::unix::fs::symlink(&dir, nas.join("up")).unwrap();
                std::os::unix::fs::symlink(nas.join("Boards"), nas.join("boards-link")).unwrap();
            }
            let folder = Folder {
                id: 1,
                name: "Archive".into(),
                path: nas,
                write: true,
                mounted: false,
                workspace: 1,
            };
            Nas { dir, folder }
        }

        fn ask(&self, job: Value) -> Result<Answer, Problem> {
            answer(&self.folder, &job)
        }

        fn json(&self, job: Value) -> Value {
            match self.ask(job).unwrap() {
                Answer::Json(v) => v,
                Answer::Bytes(_) => panic!("bytes"),
            }
        }

        fn code(&self, job: Value) -> &'static str {
            self.ask(job).unwrap_err().code
        }
    }

    impl Drop for Nas {
        fn drop(&mut self) {
            let _ = fs::remove_dir_all(&self.dir);
        }
    }

    fn names(v: &Value) -> Vec<(String, bool)> {
        v["entries"]
            .as_array()
            .unwrap()
            .iter()
            .map(|e| (e["name"].as_str().unwrap().to_string(), e["dir"].as_bool().unwrap()))
            .collect()
    }

    #[test]
    fn lists_folders_first_without_hidden_files_nor_links_out() {
        let nas = Nas::new("ls");
        let v = nas.json(json!({ "op": "ls", "path": "" }));
        let mut want = vec![("Boards".to_string(), true)];
        if cfg!(unix) {
            want.push(("boards-link".into(), true)); // a link that stays inside is shown
        }
        want.extend([("empty.txt".into(), false)]);
        assert_eq!(names(&v), want);
        assert_eq!(v["cut"], false);
        let e = &v["entries"][want.len() - 1];
        assert_eq!(e["size"], 0);
        assert!(e["mtime"].as_i64().unwrap() > 1_600_000_000_000);
        assert!(v["entries"][0].get("size").is_none(), "no size for folders");

        let v = nas.json(json!({ "op": "ls", "path": "Boards" }));
        assert_eq!(
            names(&v),
            [("Relè; rev B".to_string(), true), ("note one.txt".to_string(), false)]
        );
        assert_eq!(nas.code(json!({ "op": "ls", "path": "Boards/note one.txt" })), "notdir");
        assert_eq!(nas.code(json!({ "op": "ls", "path": "Nothing" })), "missing");
    }

    #[test]
    fn nothing_outside_the_folder() {
        let nas = Nas::new("out");
        for p in [
            "../outside.txt",
            "Boards/../../outside.txt",
            ".secret",
            "Thumbs.db",
            "a\0b",
        ] {
            assert_eq!(nas.code(json!({ "op": "stat", "path": p })), "missing", "{p}");
        }
        #[cfg(unix)]
        for p in ["escape.txt", "up/outside.txt", "up"] {
            assert_eq!(nas.code(json!({ "op": "stat", "path": p })), "missing", "{p}");
            assert_eq!(
                nas.code(json!({ "op": "write", "path": p, "name": "x.txt", "size": 1 })),
                "missing"
            );
        }
        // Through a link that stays inside: fine.
        #[cfg(unix)]
        assert_eq!(
            nas.json(json!({ "op": "stat", "path": "boards-link/note one.txt" }))["size"],
            5
        );
        assert!(!nas.dir.join("x.txt").exists());
    }

    #[test]
    fn reads_pieces_of_one_version_of_a_file() {
        let nas = Nas::new("read");
        let st = nas.json(json!({ "op": "stat", "path": "Boards/note one.txt" }));
        assert_eq!(st["name"], "note one.txt");
        assert_eq!(st["dir"], false);
        let piece = |offset: u64, length: u64, size: &Value, mtime: &Value| {
            nas.ask(
                json!({ "op": "read", "path": "Boards/note one.txt", "offset": offset, "length": length,
                "size": size, "mtime": mtime }),
            )
        };
        match piece(1, 3, &st["size"], &st["mtime"]).unwrap() {
            Answer::Bytes(b) => assert_eq!(b, b"ell"),
            _ => panic!(),
        }
        match piece(3, 100, &st["size"], &st["mtime"]).unwrap() {
            Answer::Bytes(b) => assert_eq!(b, b"lo"), // never past the end
            _ => panic!(),
        }
        assert_eq!(piece(0, 5, &json!(6), &st["mtime"]).unwrap_err().code, "changed");
        assert_eq!(piece(0, 5, &st["size"], &json!(1)).unwrap_err().code, "changed");
        assert_eq!(
            nas.code(json!({ "op": "read", "path": "Boards", "offset": 0, "length": 1, "size": 0, "mtime": 0 })),
            "notfile"
        );
        assert_eq!(nas.code(json!({ "op": "chmod", "path": "Boards" })), "failed");
    }

    #[test]
    fn finds_by_words_level_by_level() {
        let nas = Nas::new("find");
        let v = nas.json(json!({ "op": "find", "path": "", "q": "RELAY data" }));
        let paths: Vec<_> = v["entries"]
            .as_array()
            .unwrap()
            .iter()
            .map(|e| e["path"].clone())
            .collect();
        assert_eq!(paths, [json!("Boards/Relè; rev B/relay-datasheet.pdf")]);
        // The same accented letter, composed or not.
        let v = nas.json(json!({ "op": "find", "path": "Boards", "q": "rele\u{300}" }));
        assert_eq!(v["entries"][0]["path"], "Boards/Relè; rev B");
        let v = nas.json(json!({ "op": "find", "path": "", "q": "secret" }));
        assert_eq!(v["entries"].as_array().unwrap().len(), 0);
        // Links are not followed: "boards-link" itself is not a folder for the search.
        let v = nas.json(json!({ "op": "find", "path": "", "q": "note" }));
        assert_eq!(v["entries"].as_array().unwrap().len(), 1);
    }

    #[test]
    fn writes_new_files_never_over_another() {
        let nas = Nas::new("write");
        let job = json!({ "op": "write", "path": "Boards", "name": "note one.txt", "size": 7 });
        let (_, disk, rel, size) = prepare_write(&nas.folder, &job).unwrap();
        assert_eq!(rel, "Boards/note one (2).txt");
        assert_eq!(size, 7);
        assert_eq!(
            disk,
            fs::canonicalize(&nas.folder.path)
                .unwrap()
                .join("Boards/note one (2).txt")
        );
        assert_eq!(
            fs::read_to_string(nas.folder.path.join("Boards/note one.txt")).unwrap(),
            "hello"
        );
        let (_, _, rel, _) = prepare_write(&nas.folder, &job).unwrap();
        assert_eq!(rel, "Boards/note one (3).txt");
        for bad in ["", "a/b", "a\\b", ".hidden", "~$lock.docx", "desktop.ini"] {
            let job = json!({ "op": "write", "path": "", "name": bad, "size": 1 });
            assert_eq!(prepare_write(&nas.folder, &job).unwrap_err().code, "failed", "{bad}");
        }
        let into_file = json!({ "op": "write", "path": "empty.txt", "name": "x", "size": 1 });
        assert_eq!(prepare_write(&nas.folder, &into_file).unwrap_err().code, "notdir");

        let mut ro = nas.folder.clone();
        ro.write = false;
        assert_eq!(prepare_write(&ro, &job).unwrap_err().code, "readonly");
        assert_eq!(
            answer(&ro, &json!({ "op": "mkdir", "path": "", "name": "New" }))
                .unwrap_err()
                .code,
            "readonly"
        );
    }

    #[test]
    fn makes_folders_and_takes_one_already_there() {
        let nas = Nas::new("mkdir");
        let v = nas.json(json!({ "op": "mkdir", "path": "Boards", "name": "Rev C" }));
        assert_eq!(v["path"], "Boards/Rev C");
        assert!(nas.folder.path.join("Boards/Rev C").is_dir());
        let v = nas.json(json!({ "op": "mkdir", "path": "/Boards/", "name": "Rev C" }));
        assert_eq!(v["path"], "Boards/Rev C");
        assert_eq!(
            nas.code(json!({ "op": "mkdir", "path": "", "name": "empty.txt" })),
            "failed"
        );
        assert_eq!(nas.code(json!({ "op": "mkdir", "path": "", "name": ".git" })), "failed");
    }

    #[test]
    fn numbers_names_like_the_cli() {
        assert_eq!(numbered("report.pdf", 1), "report.pdf");
        assert_eq!(numbered("report.pdf", 2), "report (2).pdf");
        assert_eq!(numbered("archive.tar.gz", 3), "archive.tar (3).gz");
        assert_eq!(numbered("README", 2), "README (2)");
        assert_eq!(numbered("odd.", 2), "odd (2).");
        assert_eq!(numbered("Relè v1.2.hex", 2), "Relè v1.2 (2).hex");
    }

    #[test]
    fn an_unmounted_file_server_is_not_written_on_the_home_disk() {
        let nas = Nas::new("mount");
        let mut gone = nas.folder.clone();
        gone.path = nas.dir.join("not-mounted");
        assert_eq!(
            answer(&gone, &json!({ "op": "ls", "path": "" })).unwrap_err().code,
            "unmounted"
        );
        // Connected on another disk, now on the home's: the empty mount point.
        let mut empty = nas.folder.clone();
        empty.mounted = true;
        if !is_mounted(&nas.folder.path) {
            assert_eq!(
                answer(&empty, &json!({ "op": "ls", "path": "" })).unwrap_err().code,
                "unmounted"
            );
        }
    }

    #[test]
    fn never_the_whole_computer_nor_the_home() {
        let home = home().unwrap();
        assert!(too_much(Path::new("/")));
        assert!(too_much(&home));
        assert!(too_much(home.parent().unwrap()));
        assert!(!too_much(&home.join("Documents")));
    }

    #[test]
    fn sorts_like_the_cli() {
        let mut v = vec!["v10.hex", "v2.hex", "Beta", "alpha", "èco", "eco", "_draft", "10", "9"];
        v.sort_by(|a, b| natural(a, b));
        assert_eq!(
            v,
            ["_draft", "9", "10", "alpha", "Beta", "eco", "èco", "v2.hex", "v10.hex"]
        );
    }
}
