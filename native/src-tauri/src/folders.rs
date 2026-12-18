// Whole folders uploaded from this computer: the folder chosen in the system dialog is walked here and its files are
// read in pieces by the server's UI (public/js/native.js), which uploads them with the app's usual requests.
//
// The page can read only inside a folder the person chose in the dialog during this run of the app, by the number
// pick_folder gave it: not any path of the disk.
use regex::Regex;
use serde::Serialize;
use std::{
    fs,
    io::{Read, Seek, SeekFrom},
    path::{Path, PathBuf},
    sync::LazyLock,
};

// Hidden and system files: the same rule as cli/lib/foldershare.js (connected folders), so a folder uploaded from
// here holds what the same folder connected with `org files connect` shows.
static HIDDEN: LazyLock<Regex> = LazyLock::new(|| {
    Regex::new(r"(?i)^(\.|~\$|@eaDir$|#recycle$|\$RECYCLE\.BIN$|System Volume Information$|Thumbs\.db$|desktop\.ini$)")
        .unwrap()
});

#[cfg_attr(mobile, allow(dead_code))] // no folder dialog on phones
pub const MAX_FILES: usize = 5000;
/// What one read_file call gives: a file goes in pieces, so a large one never passes through the IPC at once.
pub const CHUNK: u64 = 8 * 1024 * 1024;

pub fn hidden(name: &str) -> bool {
    HIDDEN.is_match(name)
}

#[derive(Serialize)]
pub struct Entry {
    pub rel: String, // "sub/dir/name.pdf", always with "/"
    pub size: u64,
}

#[derive(Serialize)]
pub struct Tree {
    pub root: usize, // what read_file asks with
    pub name: String,
    pub dirs: Vec<String>, // the folders inside, parents before children (empty ones too)
    pub files: Vec<Entry>,
    pub skipped: usize, // hidden and system files, links, unreadable entries
}

/// The folder's files, breadth first. Links are not followed (they may lead out of the folder, or round in a loop).
#[cfg_attr(mobile, allow(dead_code))]
pub fn walk(root: &Path, id: usize) -> Result<Tree, String> {
    let name = root
        .file_name()
        .map(|n| n.to_string_lossy().into_owned())
        .unwrap_or_else(|| "folder".into());
    let mut tree = Tree {
        root: id,
        name,
        dirs: vec![],
        files: vec![],
        skipped: 0,
    };
    let mut queue = vec![(root.to_path_buf(), String::new())];
    while !queue.is_empty() {
        let mut next = vec![];
        for (dir, at) in queue {
            let mut list: Vec<_> = match fs::read_dir(&dir) {
                Ok(r) => r.filter_map(Result::ok).collect(),
                Err(_) => {
                    tree.skipped += 1;
                    continue;
                }
            };
            list.sort_by_key(|e| e.file_name());
            for e in list {
                let Some(name) = e.file_name().to_str().map(String::from) else {
                    tree.skipped += 1; // a name that is not UTF-8 cannot travel in a URL as it is
                    continue;
                };
                let Ok(ft) = e.file_type() else {
                    tree.skipped += 1;
                    continue;
                };
                if hidden(&name) || ft.is_symlink() {
                    tree.skipped += 1;
                    continue;
                }
                let rel = if at.is_empty() { name } else { format!("{at}/{name}") };
                if ft.is_dir() {
                    tree.dirs.push(rel.clone());
                    next.push((e.path(), rel));
                } else if ft.is_file() {
                    if tree.files.len() >= MAX_FILES {
                        return Err(format!("More than {MAX_FILES} files: choose a smaller folder"));
                    }
                    tree.files.push(Entry {
                        rel,
                        size: e.metadata().map(|m| m.len()).unwrap_or(0),
                    });
                } else {
                    tree.skipped += 1; // sockets, devices…
                }
            }
        }
        queue = next;
    }
    Ok(tree)
}

/// The file at rel inside root, checked: no way out of the folder (.., links), nothing hidden.
pub fn resolve(root: &Path, rel: &str) -> Result<PathBuf, String> {
    let missing = || "File not found in the chosen folder".to_string();
    let parts: Vec<&str> = rel.split('/').collect();
    if parts
        .iter()
        .any(|p| p.is_empty() || *p == "." || *p == ".." || p.contains('\\') || p.contains('\0') || hidden(p))
    {
        return Err(missing());
    }
    let path = parts.iter().fold(root.to_path_buf(), |p, x| p.join(x));
    let real = fs::canonicalize(&path).map_err(|_| missing())?;
    let real_root = fs::canonicalize(root).map_err(|_| missing())?;
    if !real.starts_with(&real_root) || !real.is_file() {
        return Err(missing());
    }
    Ok(real)
}

/// Up to CHUNK bytes of the file from offset: fewer means the end of the file.
pub fn read_chunk(path: &Path, offset: u64) -> Result<Vec<u8>, String> {
    let mut f = fs::File::open(path).map_err(|e| e.to_string())?;
    f.seek(SeekFrom::Start(offset)).map_err(|e| e.to_string())?;
    let mut buf = Vec::with_capacity(CHUNK as usize);
    f.take(CHUNK).read_to_end(&mut buf).map_err(|e| e.to_string())?;
    Ok(buf)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn hides_like_the_cli() {
        for n in [
            ".DS_Store",
            ".git",
            "~$report.docx",
            "@eaDir",
            "#recycle",
            "$RECYCLE.BIN",
            "Thumbs.db",
            "desktop.ini",
            "DESKTOP.INI",
        ] {
            assert!(hidden(n), "{n}");
        }
        for n in ["report.docx", "a.b", "eaDir", "recycle"] {
            assert!(!hidden(n), "{n}");
        }
    }

    #[test]
    fn walks_and_stays_inside() {
        let dir = std::env::temp_dir().join(format!("organizer-walk-{}", std::process::id()));
        let _ = fs::remove_dir_all(&dir);
        fs::create_dir_all(dir.join("Board A/fw")).unwrap();
        fs::create_dir_all(dir.join(".git")).unwrap();
        fs::create_dir_all(dir.join("empty")).unwrap();
        fs::write(dir.join("Board A/schematic.pdf"), b"pdf").unwrap();
        fs::write(dir.join("Board A/fw/v1.2.hex"), b"hex").unwrap();
        fs::write(dir.join(".DS_Store"), b"x").unwrap();
        fs::write(dir.join("notes.txt"), b"notes").unwrap();

        let t = walk(&dir, 0).unwrap();
        assert_eq!(t.dirs, ["Board A", "empty", "Board A/fw"]);
        let files: Vec<_> = t.files.iter().map(|f| f.rel.as_str()).collect();
        assert_eq!(files, ["notes.txt", "Board A/schematic.pdf", "Board A/fw/v1.2.hex"]);
        assert_eq!(t.skipped, 2);

        assert_eq!(
            read_chunk(&resolve(&dir, "Board A/fw/v1.2.hex").unwrap(), 1).unwrap(),
            b"ex"
        );
        for bad in [
            "../x",
            "Board A/../notes.txt",
            ".DS_Store",
            "/etc/passwd",
            "",
            "Board A",
            "missing.txt",
        ] {
            assert!(resolve(&dir, bad).is_err(), "{bad}");
        }
        fs::remove_dir_all(&dir).unwrap();
    }
}
