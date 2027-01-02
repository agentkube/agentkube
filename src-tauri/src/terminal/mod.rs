mod cluster_env;

use cluster_env::{choice_folder, ClusterEnv, TerminalCluster};
use portable_pty::{CommandBuilder, NativePtySystem, PtyPair, PtySize, PtySystem};
use serde::{Deserialize, Serialize};
use std::collections::HashMap;
use std::io::{Read, Write};
use std::sync::{mpsc, Arc, Mutex};
use std::thread;
use tauri::State;
use uuid::Uuid;

/// Terminal session type
#[derive(Debug, Clone, Serialize, Deserialize, PartialEq)]
pub enum SessionType {
    Local,
    K8s {
        pod: String,
        container: String,
        namespace: String,
    },
}

/// Terminal session info returned to frontend
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct TerminalSessionInfo {
    pub id: String,
    pub session_type: SessionType,
    pub name: String,
    pub created_at: u64,
}

/// Internal PTY session
struct PtySession {
    id: String,
    session_type: SessionType,
    name: String,
    created_at: u64,
    #[allow(dead_code)]
    pty_pair: PtyPair,
    writer: Arc<Mutex<Box<dyn Write + Send>>>,
    output_receiver: mpsc::Receiver<Vec<u8>>,
    _reader_thread: thread::JoinHandle<()>,
    // Removes the tab's cluster file when the session is closed
    _cluster: Option<ClusterEnv>,
}

/// Terminal session manager state
pub struct TerminalManager {
    sessions: HashMap<String, PtySession>,
}

impl TerminalManager {
    pub fn new() -> Self {
        Self {
            sessions: HashMap::new(),
        }
    }
}

impl Default for TerminalManager {
    fn default() -> Self {
        Self::new()
    }
}

/// Global terminal manager state type for Tauri
pub type TerminalManagerState = Arc<Mutex<TerminalManager>>;

/// Terminal profile information
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct TerminalProfile {
    pub id: String,
    pub name: String,
    pub shell_path: String,
    pub icon: Option<String>,
    pub is_default: bool,
}

/// Get the default shell for the current platform
fn get_default_shell() -> String {
    #[cfg(target_os = "windows")]
    {
        std::env::var("COMSPEC").unwrap_or_else(|_| "powershell.exe".to_string())
    }
    #[cfg(not(target_os = "windows"))]
    {
        std::env::var("SHELL").unwrap_or_else(|_| "/bin/bash".to_string())
    }
}

/// Check if a shell/program exists at the given path
fn shell_exists(path: &str) -> bool {
    std::path::Path::new(path).exists() || which::which(path).is_ok()
}

/// Get available terminal profiles for the current platform
#[tauri::command]
pub async fn get_available_profiles() -> Result<Vec<TerminalProfile>, String> {
    let default_shell = get_default_shell();
    let mut profiles = Vec::new();

    #[cfg(target_os = "windows")]
    {
        // PowerShell
        if shell_exists("powershell.exe") {
            profiles.push(TerminalProfile {
                id: "powershell".to_string(),
                name: "PowerShell".to_string(),
                shell_path: "powershell.exe".to_string(),
                icon: Some("powershell".to_string()),
                is_default: default_shell.to_lowercase().contains("powershell"),
            });
        }

        // PowerShell Core (pwsh)
        if shell_exists("pwsh.exe") || shell_exists("pwsh") {
            profiles.push(TerminalProfile {
                id: "pwsh".to_string(),
                name: "PowerShell Core".to_string(),
                shell_path: if shell_exists("pwsh.exe") {
                    "pwsh.exe".to_string()
                } else {
                    "pwsh".to_string()
                },
                icon: Some("powershell".to_string()),
                is_default: false,
            });
        }

        // Command Prompt
        if shell_exists("cmd.exe") {
            profiles.push(TerminalProfile {
                id: "cmd".to_string(),
                name: "Command Prompt".to_string(),
                shell_path: "cmd.exe".to_string(),
                icon: Some("cmd".to_string()),
                is_default: default_shell.to_lowercase().contains("cmd"),
            });
        }

        // Git Bash - check common installation paths
        let git_bash_paths = [
            "C:\\Program Files\\Git\\bin\\bash.exe",
            "C:\\Program Files (x86)\\Git\\bin\\bash.exe",
            "C:\\Git\\bin\\bash.exe",
        ];
        for path in git_bash_paths.iter() {
            if shell_exists(path) {
                profiles.push(TerminalProfile {
                    id: "git-bash".to_string(),
                    name: "Git Bash".to_string(),
                    shell_path: path.to_string(),
                    icon: Some("git".to_string()),
                    is_default: false,
                });
                break;
            }
        }

        // WSL Bash
        if shell_exists("wsl.exe") {
            profiles.push(TerminalProfile {
                id: "wsl".to_string(),
                name: "WSL".to_string(),
                shell_path: "wsl.exe".to_string(),
                icon: Some("linux".to_string()),
                is_default: false,
            });
        }
    }

    #[cfg(not(target_os = "windows"))]
    {
        // Zsh
        if shell_exists("/bin/zsh") || shell_exists("/usr/bin/zsh") || shell_exists("zsh") {
            let zsh_path = if shell_exists("/bin/zsh") {
                "/bin/zsh"
            } else if shell_exists("/usr/bin/zsh") {
                "/usr/bin/zsh"
            } else {
                "zsh"
            };
            profiles.push(TerminalProfile {
                id: "zsh".to_string(),
                name: "zsh".to_string(),
                shell_path: zsh_path.to_string(),
                icon: Some("zsh".to_string()),
                is_default: default_shell.contains("zsh"),
            });
        }

        // Bash
        if shell_exists("/bin/bash") || shell_exists("/usr/bin/bash") || shell_exists("bash") {
            let bash_path = if shell_exists("/bin/bash") {
                "/bin/bash"
            } else if shell_exists("/usr/bin/bash") {
                "/usr/bin/bash"
            } else {
                "bash"
            };
            profiles.push(TerminalProfile {
                id: "bash".to_string(),
                name: "bash".to_string(),
                shell_path: bash_path.to_string(),
                icon: Some("bash".to_string()),
                is_default: default_shell.contains("bash"),
            });
        }

        // Fish
        if shell_exists("/usr/bin/fish")
            || shell_exists("/usr/local/bin/fish")
            || shell_exists("fish")
        {
            let fish_path = if shell_exists("/usr/bin/fish") {
                "/usr/bin/fish"
            } else if shell_exists("/usr/local/bin/fish") {
                "/usr/local/bin/fish"
            } else {
                "fish"
            };
            profiles.push(TerminalProfile {
                id: "fish".to_string(),
                name: "fish".to_string(),
                shell_path: fish_path.to_string(),
                icon: Some("fish".to_string()),
                is_default: default_shell.contains("fish"),
            });
        }

        // Sh (fallback)
        if shell_exists("/bin/sh") {
            profiles.push(TerminalProfile {
                id: "sh".to_string(),
                name: "sh".to_string(),
                shell_path: "/bin/sh".to_string(),
                icon: Some("sh".to_string()),
                is_default: default_shell == "/bin/sh",
            });
        }

        // Nu Shell
        if shell_exists("nu") || shell_exists("/usr/bin/nu") || shell_exists("/usr/local/bin/nu") {
            let nu_path = if shell_exists("/usr/bin/nu") {
                "/usr/bin/nu"
            } else if shell_exists("/usr/local/bin/nu") {
                "/usr/local/bin/nu"
            } else {
                "nu"
            };
            profiles.push(TerminalProfile {
                id: "nushell".to_string(),
                name: "Nushell".to_string(),
                shell_path: nu_path.to_string(),
                icon: Some("nushell".to_string()),
                is_default: default_shell.contains("nu"),
            });
        }
    }

    // Sort so default is first
    profiles.sort_by(|a, b| b.is_default.cmp(&a.is_default));

    Ok(profiles)
}

/// Create a new local terminal session
#[tauri::command]
pub async fn create_local_shell(
    state: State<'_, TerminalManagerState>,
    name: Option<String>,
    cols: Option<u16>,
    rows: Option<u16>,
    initial_command: Option<String>,
    shell_path: Option<String>,
    cluster: Option<TerminalCluster>,
) -> Result<TerminalSessionInfo, String> {
    let size = PtySize {
        rows: rows.unwrap_or(24),
        cols: cols.unwrap_or(80),
        pixel_width: 0,
        pixel_height: 0,
    };

    let session_id = Uuid::new_v4().to_string();
    let cluster = cluster
        .map(|c| ClusterEnv::new(&choice_folder()?, &session_id, &c.kubeconfig, &c.context))
        .transpose()?;
    let session = start_session(session_id, name, size, initial_command, shell_path, cluster)?;

    let session_info = TerminalSessionInfo {
        id: session.id.clone(),
        session_type: session.session_type.clone(),
        name: session.name.clone(),
        created_at: session.created_at,
    };

    let mut manager = state
        .lock()
        .map_err(|e| format!("Failed to lock state: {}", e))?;
    manager.sessions.insert(session_info.id.clone(), session);

    log::info!("Created local terminal session: {}", session_info.id);

    Ok(session_info)
}

fn start_session(
    session_id: String,
    name: Option<String>,
    size: PtySize,
    initial_command: Option<String>,
    shell_path: Option<String>,
    cluster: Option<ClusterEnv>,
) -> Result<PtySession, String> {
    let pty_system = NativePtySystem::default();

    let pty_pair = pty_system
        .openpty(size)
        .map_err(|e| format!("Failed to open PTY: {}", e))?;

    // Use provided shell_path or fall back to default
    let shell = shell_path.unwrap_or_else(get_default_shell);
    let mut cmd = CommandBuilder::new(&shell);

    // Set up environment
    #[cfg(not(target_os = "windows"))]
    {
        cmd.env("TERM", "xterm-256color");
        cmd.env("COLORTERM", "truecolor");
        // Add shell-specific initialization for interactive mode
        if shell.contains("zsh") {
            cmd.args(["-i"]);
        } else if shell.contains("bash") {
            cmd.args(["--login", "-i"]);
        } else if shell.contains("fish") {
            cmd.args(["--interactive"]);
        }
    }

    #[cfg(target_os = "windows")]
    {
        // Windows-specific setup
        cmd.env("TERM", "xterm-256color");
    }

    if let Some(cluster) = &cluster {
        cluster.apply(&mut cmd);
    }

    let _child = pty_pair
        .slave
        .spawn_command(cmd)
        .map_err(|e| format!("Failed to spawn shell: {}", e))?;

    let mut reader = pty_pair
        .master
        .try_clone_reader()
        .map_err(|e| format!("Failed to clone PTY reader: {}", e))?;

    let writer = pty_pair
        .master
        .take_writer()
        .map_err(|e| format!("Failed to get PTY writer: {}", e))?;

    let writer = Arc::new(Mutex::new(writer));

    let session_id_clone = session_id.clone();
    let created_at = std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .unwrap_or_default()
        .as_secs();

    let session_name = name.unwrap_or_else(|| format!("Terminal {}", &session_id[..6]));

    // Create a channel for PTY output
    let (output_sender, output_receiver) = mpsc::channel::<Vec<u8>>();

    // Spawn a background thread to read from PTY
    let reader_thread = thread::spawn(move || {
        let mut buffer = vec![0u8; 4096];
        loop {
            match reader.read(&mut buffer) {
                Ok(0) => {
                    // EOF - PTY closed
                    log::debug!("PTY reader EOF for session {}", session_id_clone);
                    break;
                }
                Ok(n) => {
                    // Send the data to the channel
                    if output_sender.send(buffer[..n].to_vec()).is_err() {
                        // Receiver dropped, stop reading
                        log::debug!("PTY receiver dropped for session {}", session_id_clone);
                        break;
                    }
                }
                Err(e) => {
                    log::error!("Error reading from PTY: {}", e);
                    break;
                }
            }
        }
    });

    // Write the cluster setup and the initial command, if any, to the PTY after a short delay
    let startup_line = cluster.as_ref().and_then(|c| c.startup_line(&shell));
    let lines: Vec<String> = startup_line.into_iter().chain(initial_command).collect();
    if !lines.is_empty() {
        let writer_clone = Arc::clone(&writer);
        thread::spawn(move || {
            // Wait for shell to initialize
            thread::sleep(std::time::Duration::from_millis(500));

            if let Ok(mut w) = writer_clone.lock() {
                for line in lines {
                    if let Err(e) = w.write_all(format!("{}\n", line).as_bytes()) {
                        log::error!("Failed to write initial command: {}", e);
                    }
                }
                let _ = w.flush();
            }
        });
    }

    Ok(PtySession {
        id: session_id,
        session_type: SessionType::Local,
        name: session_name,
        created_at,
        pty_pair,
        writer,
        output_receiver,
        _reader_thread: reader_thread,
        _cluster: cluster,
    })
}

/// Write data to a terminal session
#[tauri::command]
pub async fn write_to_pty(
    state: State<'_, TerminalManagerState>,
    session_id: String,
    data: String,
) -> Result<(), String> {
    let manager = state
        .lock()
        .map_err(|e| format!("Failed to lock state: {}", e))?;

    let session = manager
        .sessions
        .get(&session_id)
        .ok_or_else(|| format!("Session not found: {}", session_id))?;

    let mut writer = session
        .writer
        .lock()
        .map_err(|e| format!("Failed to lock writer: {}", e))?;

    writer
        .write_all(data.as_bytes())
        .map_err(|e| format!("Failed to write to PTY: {}", e))?;

    writer
        .flush()
        .map_err(|e| format!("Failed to flush PTY: {}", e))?;

    Ok(())
}

/// Read data from a terminal session (non-blocking)
#[tauri::command]
pub async fn read_from_pty(
    state: State<'_, TerminalManagerState>,
    session_id: String,
) -> Result<String, String> {
    let manager = state
        .lock()
        .map_err(|e| format!("Failed to lock state: {}", e))?;

    let session = manager
        .sessions
        .get(&session_id)
        .ok_or_else(|| format!("Session not found: {}", session_id))?;

    // Try to receive all available data without blocking
    let mut output = Vec::new();

    // Use try_recv to get data without blocking
    loop {
        match session.output_receiver.try_recv() {
            Ok(data) => {
                output.extend(data);
            }
            Err(mpsc::TryRecvError::Empty) => {
                // No more data available
                break;
            }
            Err(mpsc::TryRecvError::Disconnected) => {
                // Channel closed, PTY died
                if output.is_empty() {
                    return Err("PTY session closed".to_string());
                }
                break;
            }
        }
    }

    if output.is_empty() {
        return Ok(String::new());
    }

    // Convert to string, handling potential invalid UTF-8
    String::from_utf8(output).or_else(|e| {
        // If there's invalid UTF-8, convert lossy
        Ok(String::from_utf8_lossy(e.as_bytes()).to_string())
    })
}

/// Resize a terminal session
#[tauri::command]
pub async fn resize_pty(
    state: State<'_, TerminalManagerState>,
    session_id: String,
    cols: u16,
    rows: u16,
) -> Result<(), String> {
    let manager = state
        .lock()
        .map_err(|e| format!("Failed to lock state: {}", e))?;

    let session = manager
        .sessions
        .get(&session_id)
        .ok_or_else(|| format!("Session not found: {}", session_id))?;

    session
        .pty_pair
        .master
        .resize(PtySize {
            rows,
            cols,
            pixel_width: 0,
            pixel_height: 0,
        })
        .map_err(|e| format!("Failed to resize PTY: {}", e))?;

    log::debug!(
        "Resized terminal session {} to {}x{}",
        session_id,
        cols,
        rows
    );

    Ok(())
}

/// Close a terminal session
#[tauri::command]
pub async fn close_session(
    state: State<'_, TerminalManagerState>,
    session_id: String,
) -> Result<(), String> {
    let mut manager = state
        .lock()
        .map_err(|e| format!("Failed to lock state: {}", e))?;

    if manager.sessions.remove(&session_id).is_some() {
        log::info!("Closed terminal session: {}", session_id);
        Ok(())
    } else {
        Err(format!("Session not found: {}", session_id))
    }
}

/// Get all terminal sessions
#[tauri::command]
pub async fn get_all_sessions(
    state: State<'_, TerminalManagerState>,
) -> Result<Vec<TerminalSessionInfo>, String> {
    let manager = state
        .lock()
        .map_err(|e| format!("Failed to lock state: {}", e))?;

    let sessions: Vec<TerminalSessionInfo> = manager
        .sessions
        .values()
        .map(|s| TerminalSessionInfo {
            id: s.id.clone(),
            session_type: s.session_type.clone(),
            name: s.name.clone(),
            created_at: s.created_at,
        })
        .collect();

    Ok(sessions)
}

/// Rename a terminal session
#[tauri::command]
pub async fn rename_session(
    state: State<'_, TerminalManagerState>,
    session_id: String,
    new_name: String,
) -> Result<(), String> {
    let mut manager = state
        .lock()
        .map_err(|e| format!("Failed to lock state: {}", e))?;

    let session = manager
        .sessions
        .get_mut(&session_id)
        .ok_or_else(|| format!("Session not found: {}", session_id))?;

    session.name = new_name.clone();
    log::info!("Renamed terminal session {} to {}", session_id, new_name);

    Ok(())
}

/// Close all terminal sessions
#[tauri::command]
pub async fn close_all_sessions(state: State<'_, TerminalManagerState>) -> Result<(), String> {
    let mut manager = state
        .lock()
        .map_err(|e| format!("Failed to lock state: {}", e))?;

    let session_count = manager.sessions.len();
    manager.sessions.clear();

    log::info!("Closed {} terminal sessions", session_count);

    Ok(())
}

/// Launch an external terminal application
#[tauri::command]
pub async fn launch_external_terminal(
    terminal_type: String,
    working_directory: Option<String>,
    command: Option<String>,
) -> Result<(), String> {
    let cwd = working_directory.unwrap_or_else(|| {
        dirs::home_dir()
            .map(|p| p.to_string_lossy().to_string())
            .unwrap_or_else(|| ".".to_string())
    });

    #[cfg(target_os = "macos")]
    {
        match terminal_type.as_str() {
            "iterm" | "iTerm" => {
                let script = if let Some(cmd) = command {
                    format!(
                        r#"tell application "iTerm"
                            create window with default profile
                            tell current session of current window
                                write text "cd {} && {}"
                            end tell
                        end tell"#,
                        cwd, cmd
                    )
                } else {
                    format!(
                        r#"tell application "iTerm"
                            create window with default profile
                            tell current session of current window
                                write text "cd {}"
                            end tell
                        end tell"#,
                        cwd
                    )
                };

                std::process::Command::new("osascript")
                    .args(["-e", &script])
                    .spawn()
                    .map_err(|e| format!("Failed to launch iTerm: {}", e))?;
            }
            "alacritty" => {
                let mut cmd = std::process::Command::new("open");
                cmd.args(["-a", "Alacritty", "--args", "--working-directory", &cwd]);
                if let Some(c) = command {
                    cmd.args(["-e", &c]);
                }
                cmd.spawn()
                    .map_err(|e| format!("Failed to launch Alacritty: {}", e))?;
            }
            _ => {
                // Default to Terminal.app
                let script = if let Some(cmd) = command {
                    format!(
                        r#"tell application "Terminal"
                            do script "cd {} && {}"
                            activate
                        end tell"#,
                        cwd, cmd
                    )
                } else {
                    format!(
                        r#"tell application "Terminal"
                            do script "cd {}"
                            activate
                        end tell"#,
                        cwd
                    )
                };

                std::process::Command::new("osascript")
                    .args(["-e", &script])
                    .spawn()
                    .map_err(|e| format!("Failed to launch Terminal: {}", e))?;
            }
        }
    }

    #[cfg(target_os = "linux")]
    {
        match terminal_type.as_str() {
            "alacritty" => {
                let mut cmd = std::process::Command::new("alacritty");
                cmd.args(["--working-directory", &cwd]);
                if let Some(c) = command {
                    cmd.args(["-e", "sh", "-c", &c]);
                }
                cmd.spawn()
                    .map_err(|e| format!("Failed to launch Alacritty: {}", e))?;
            }
            "gnome-terminal" => {
                let mut cmd = std::process::Command::new("gnome-terminal");
                cmd.args(["--working-directory", &cwd]);
                if let Some(c) = command {
                    cmd.args(["--", "sh", "-c", &c]);
                }
                cmd.spawn()
                    .map_err(|e| format!("Failed to launch GNOME Terminal: {}", e))?;
            }
            "konsole" => {
                let mut cmd = std::process::Command::new("konsole");
                cmd.args(["--workdir", &cwd]);
                if let Some(c) = command {
                    cmd.args(["-e", "sh", "-c", &c]);
                }
                cmd.spawn()
                    .map_err(|e| format!("Failed to launch Konsole: {}", e))?;
            }
            _ => {
                // Try xterm as fallback
                let mut cmd = std::process::Command::new("xterm");
                if let Some(c) = command {
                    cmd.args(["-e", &format!("cd {} && {}", cwd, c)]);
                } else {
                    cmd.args(["-e", &format!("cd {} && $SHELL", cwd)]);
                }
                cmd.spawn()
                    .map_err(|e| format!("Failed to launch xterm: {}", e))?;
            }
        }
    }

    #[cfg(target_os = "windows")]
    {
        match terminal_type.as_str() {
            "windows-terminal" | "wt" => {
                let mut cmd = std::process::Command::new("wt.exe");
                cmd.args(["-d", &cwd]);
                if let Some(c) = command {
                    cmd.args(["cmd", "/c", &c]);
                }
                cmd.spawn()
                    .map_err(|e| format!("Failed to launch Windows Terminal: {}", e))?;
            }
            "powershell" => {
                let mut cmd = std::process::Command::new("powershell.exe");
                cmd.args(["-NoExit", "-Command", &format!("Set-Location '{}'", cwd)]);
                if let Some(c) = command {
                    cmd.args([";", &c]);
                }
                cmd.spawn()
                    .map_err(|e| format!("Failed to launch PowerShell: {}", e))?;
            }
            _ => {
                // Default to cmd
                let mut cmd = std::process::Command::new("cmd.exe");
                cmd.args(["/K", &format!("cd /d {}", cwd)]);
                if let Some(c) = command {
                    cmd.args(["&&", &c]);
                }
                cmd.spawn()
                    .map_err(|e| format!("Failed to launch cmd: {}", e))?;
            }
        }
    }

    Ok(())
}
