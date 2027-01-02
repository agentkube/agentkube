//! Points one terminal tab at one cluster, without changing the user's kubeconfig.
//!
//! kubectl takes the current cluster from the first file in KUBECONFIG that names one, and
//! `kubectl config use-context` writes to the first file. So each tab gets a small file of its
//! own, which holds only that choice, in front of the real kubeconfig.

use portable_pty::CommandBuilder;
use serde::Deserialize;
use std::fs::{self, OpenOptions};
use std::io::Write;
use std::path::{Path, PathBuf};

/// The cluster a terminal should use: its real name, and the file that has it
#[derive(Debug, Clone, Deserialize)]
pub struct TerminalCluster {
    pub kubeconfig: String,
    pub context: String,
}

pub struct ClusterEnv {
    choice_file: PathBuf,
    kubeconfig: String,
}

impl ClusterEnv {
    pub fn new(
        folder: &Path,
        session_id: &str,
        kubeconfig: &str,
        context: &str,
    ) -> Result<Self, String> {
        let choice_file = folder.join(format!("{}.json", session_id));
        let kubeconfig = std::env::join_paths([choice_file.as_path(), Path::new(kubeconfig)])
            .map_err(|e| format!("This kubeconfig path cannot be used in a terminal: {}", e))?
            .into_string()
            .map_err(|_| "This kubeconfig path cannot be used in a terminal".to_string())?;

        write_choice(folder, &choice_file, context)
            .map_err(|e| format!("Failed to choose the cluster for this terminal: {}", e))?;

        Ok(Self {
            choice_file,
            kubeconfig,
        })
    }

    pub fn apply(&self, cmd: &mut CommandBuilder) {
        cmd.env("KUBECONFIG", &self.kubeconfig);

        // WSL only receives the variables listed here. "/l" converts a list of Windows paths.
        #[cfg(target_os = "windows")]
        {
            let shared = match std::env::var("WSLENV") {
                Ok(list) if !list.is_empty() => format!("{}:KUBECONFIG/l", list),
                _ => "KUBECONFIG/l".to_string(),
            };
            cmd.env("WSLENV", shared);
        }
    }

    /// Returns a line to type once the shell is ready, because a startup file such as .zshrc
    /// may set KUBECONFIG again. Other shells keep the value from `apply`.
    pub fn startup_line(&self, shell: &str) -> Option<String> {
        let shell = Path::new(shell).file_stem()?.to_str()?.to_lowercase();
        match shell.as_str() {
            "zsh" | "bash" | "sh" | "fish" => Some(format!(
                "export KUBECONFIG='{}'; clear",
                self.kubeconfig.replace('\'', r"'\''")
            )),
            "powershell" | "pwsh" => Some(format!(
                "$env:KUBECONFIG='{}'; clear",
                self.kubeconfig.replace('\'', "''")
            )),
            _ => None,
        }
    }
}

impl Drop for ClusterEnv {
    fn drop(&mut self) {
        if let Err(e) = fs::remove_file(&self.choice_file) {
            log::warn!("Failed to remove a terminal's cluster file: {}", e);
        }
    }
}

/// Folder for the files of open tabs. It is not a temporary folder, because the system may
/// empty those while a tab is open, and the tab would then use another cluster.
pub fn choice_folder() -> Result<PathBuf, String> {
    dirs::home_dir()
        .map(|home| home.join(".agentkube").join("terminals"))
        .ok_or_else(|| "Failed to find the home folder".to_string())
}

fn write_choice(folder: &Path, file: &Path, context: &str) -> std::io::Result<()> {
    fs::create_dir_all(folder)?;

    let mut options = OpenOptions::new();
    options.write(true).create_new(true);
    #[cfg(unix)]
    {
        use std::os::unix::fs::OpenOptionsExt;
        options.mode(0o600);
    }

    // kubectl also reads JSON, which quotes any name safely
    let choice = serde_json::json!({
        "apiVersion": "v1",
        "kind": "Config",
        "current-context": context,
    });
    options.open(file)?.write_all(choice.to_string().as_bytes())
}

#[cfg(test)]
mod tests {
    use super::*;

    const CONTEXT: &str = "arn:aws:eks:eu-west-1:1:cluster/o'brien \"one\"";

    fn test_folder() -> PathBuf {
        std::env::temp_dir().join(format!("agentkube-test-{}", uuid::Uuid::new_v4()))
    }

    #[test]
    fn a_tab_has_its_own_choice_until_it_closes() {
        let folder = test_folder();
        let first = ClusterEnv::new(&folder, "first", "config", CONTEXT).unwrap();
        let second = ClusterEnv::new(&folder, "second", "config", "other").unwrap();

        let text = fs::read_to_string(&first.choice_file).unwrap();
        let choice: serde_json::Value = serde_json::from_str(&text).unwrap();
        assert_eq!(choice["current-context"], CONTEXT);

        let files: Vec<_> = std::env::split_paths(&first.kubeconfig).collect();
        assert_eq!(files, [folder.join("first.json"), PathBuf::from("config")]);

        drop(first);
        assert!(!folder.join("first.json").exists());
        assert!(second.choice_file.exists());

        drop(second);
        fs::remove_dir(&folder).unwrap();
    }

    #[test]
    fn only_shells_it_can_write_for_get_a_startup_line() {
        let cluster = ClusterEnv {
            choice_file: PathBuf::new(),
            kubeconfig: "/it's/config".to_string(),
        };

        let unix = Some(r"export KUBECONFIG='/it'\''s/config'; clear".to_string());
        assert_eq!(cluster.startup_line("/bin/zsh"), unix);
        assert_eq!(cluster.startup_line("bash.exe"), unix);
        assert_eq!(
            cluster.startup_line("pwsh.exe").as_deref(),
            Some("$env:KUBECONFIG='/it''s/config'; clear")
        );
        for shell in ["cmd.exe", "wsl.exe", "nu", "/home/bash/other"] {
            assert_eq!(cluster.startup_line(shell), None, "{}", shell);
        }
    }

    #[cfg(unix)]
    #[test]
    fn a_shell_startup_file_cannot_change_the_cluster() {
        use crate::terminal::{start_session, PtySize};
        use std::time::{Duration, Instant};

        let home = test_folder();
        fs::create_dir_all(&home).unwrap();
        for file in [".bash_profile", ".zshrc"] {
            fs::write(
                home.join(file),
                "export KUBECONFIG=/wrong\nunset HISTFILE\n",
            )
            .unwrap();
        }
        std::env::set_var("HOME", &home);
        std::env::remove_var("ZDOTDIR");

        for shell in ["/bin/bash", "/bin/zsh"] {
            if !Path::new(shell).exists() {
                continue;
            }

            let id = uuid::Uuid::new_v4().to_string();
            let cluster = ClusterEnv::new(&home.join("it's"), &id, "/real", CONTEXT).unwrap();
            let choice_file = cluster.choice_file.clone();
            let want = format!("seen:{}:end", cluster.kubeconfig);
            let size = PtySize {
                rows: 24,
                cols: 500,
                pixel_width: 0,
                pixel_height: 0,
            };
            let command = "printf 'seen:%s:end\\n' \"$KUBECONFIG\"".to_string();
            let session = start_session(
                id,
                None,
                size,
                Some(command),
                Some(shell.to_string()),
                Some(cluster),
            )
            .unwrap();

            let mut output = String::new();
            let started = Instant::now();
            while !output.contains(&want) && started.elapsed() < Duration::from_secs(20) {
                if let Ok(data) = session.output_receiver.recv_timeout(Duration::from_secs(1)) {
                    output.push_str(&String::from_utf8_lossy(&data));
                }
            }
            assert!(output.contains(&want), "{}: {}", shell, output);

            drop(session);
            assert!(!choice_file.exists());
        }

        // A closing shell may still be writing here, so this can fail
        let _ = fs::remove_dir_all(&home);
    }
}
