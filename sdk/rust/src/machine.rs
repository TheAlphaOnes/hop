use std::{collections::BTreeMap, io::Write, path::PathBuf, thread, time::Duration};

use serde::{Deserialize, Deserializer, Serialize, de::DeserializeOwned};
use serde_json::{Value, json};

use crate::{
    End, Error, ErrorCode, Event, Session,
    base64::{self, Bytes},
    error::words,
    process::{Frame, Process},
};

/// Long enough for a computer that sleeps over a holiday.
const KEEP_LOST: Duration = Duration::from_secs(7 * 24 * 3600);

/// The `hop` program on this computer. The default takes it from the `PATH`. An
/// app that was not started from a terminal often has a short one, so give it
/// the full path.
#[derive(Clone, Debug)]
pub struct Hop {
    /// Such as `/usr/local/bin/hop`.
    pub program: PathBuf,
    /// The folder for keys and machines, if not `~/.hop`.
    pub home: Option<PathBuf>,
}

impl Default for Hop {
    fn default() -> Self {
        Self { program: "hop".into(), home: None }
    }
}

impl Hop {
    /// The version of the program.
    pub fn version(&self) -> Result<Version, Error> {
        self.ask("version", json!({}), "")
    }

    /// The paired machines.
    pub fn machines(&self) -> Result<Vec<MachineEntry>, Error> {
        self.ask("machines", json!({}), "/machines")
    }

    /// Pairs with a machine, with the code from `hop share`. The machine
    /// chooses its name if you don't.
    pub fn add(&self, code: &str, name: Option<&str>) -> Result<Machine, Error> {
        let fields = json!({"code": code, "name": name.unwrap_or_default()});
        self.ask::<String>("add", fields, "/name").map(|name| self.machine(name))
    }

    /// Gives up the access to a machine, and ends its sessions of this computer.
    pub fn remove(&self, name: &str) -> Result<(), Error> {
        self.ask("remove", json!({"machine": name}), "").map(|_: Value| ())
    }

    /// A paired machine. Does not connect.
    pub fn machine(&self, name: impl Into<String>) -> Machine {
        Machine { hop: self.clone(), name: name.into() }
    }

    fn ask<T: DeserializeOwned>(&self, op: &str, fields: Value, part: &str) -> Result<T, Error> {
        self.ask_each(op, fields, part, |_| {})
    }

    /// Asks for one answer and gives a part of it. An empty part is all of it.
    /// Output before the answer goes to `each`.
    fn ask_each<T: DeserializeOwned>(
        &self,
        op: &str,
        fields: Value,
        part: &str,
        mut each: impl FnMut(Frame),
    ) -> Result<T, Error> {
        let (_process, mut frames) = Process::start(self, op, fields)?;
        loop {
            let mut frame = frames.next()?;
            let Some(mut answer) = frame.ok.take() else {
                each(frame);
                continue;
            };
            let part = answer.pointer_mut(part).map(Value::take).unwrap_or_default();
            return serde_json::from_value(part).map_err(|error| {
                Error::new(ErrorCode::HopFailed, format!("hop gave a broken answer: {error}"))
            });
        }
    }
}

/// A list of arguments, or a text for the shell of the machine.
///
/// `["git", "log"]` starts git, and no shell sees the arguments. `"git log | head"`
/// becomes `["/bin/sh", "-c", "git log | head"]`. An [`Agent`] is a command too.
#[derive(Clone, Debug, PartialEq)]
pub struct Command(What);

#[derive(Clone, Debug, PartialEq)]
enum What {
    Arguments(Vec<String>),
    Agent(Agent),
}

/// A task for a coding agent that works on the machine by itself, in the sandbox.
/// The owner prepares it there with `hop login`. Its output is its answer. End
/// yours with `..Agent::default()`.
#[derive(Clone, Debug, Default, PartialEq, Serialize)]
pub struct Agent {
    /// `claude` or `codex`.
    pub name: String,
    /// All that it needs to know. It can't ask.
    pub task: String,
    /// Empty: what the agent chooses.
    pub model: String,
    /// Work on a git branch and a copy of its own. Needs [`Options::dir`]. The
    /// name is in [`SessionInfo::branch`].
    pub branch: bool,
    /// Id of an earlier session of this agent, to go on with its talk. Or empty.
    #[serde(rename = "continue")]
    pub continues: String,
    /// Most that it may spend, in US dollars. 0: no limit. Only for claude.
    pub budget: f64,
    /// Its own events as JSON lines, in place of text.
    pub json: bool,
    /// A browser on the machine, to look at the web app that it works on.
    pub browser: bool,
    /// It can work on the machines that its own is linked to (`hop link`). Needs full rights there.
    pub machines: bool,
    /// A file in the shared folder with a talk of this agent, to go on with it, or
    /// empty. The machine takes it away when it was used. Not together with
    /// [`Agent::continues`].
    pub chat: String,
}

impl From<Agent> for Command {
    fn from(agent: Agent) -> Self {
        Self(What::Agent(agent))
    }
}

impl From<&str> for Command {
    fn from(text: &str) -> Self {
        ["/bin/sh", "-c", text].into()
    }
}

impl From<String> for Command {
    fn from(text: String) -> Self {
        text.as_str().into()
    }
}

impl<T: Into<String>, const N: usize> From<[T; N]> for Command {
    fn from(arguments: [T; N]) -> Self {
        Vec::from(arguments).into()
    }
}

impl<T: Into<String>> From<Vec<T>> for Command {
    fn from(arguments: Vec<T>) -> Self {
        Self(What::Arguments(arguments.into_iter().map(Into::into).collect()))
    }
}

/// The input of a program.
#[derive(Clone, Debug, Default)]
pub enum Input {
    /// It ends at once.
    #[default]
    Empty,
    /// These bytes, and then it ends.
    Data(Vec<u8>),
    /// It comes later, through [`Session::take_stdin`].
    Open,
}

/// How to start a program. New versions can have more fields, so end yours with
/// `..Options::default()`.
#[derive(Clone, Debug, Default)]
pub struct Options {
    /// The folder, in the shared folder. Empty: the shared folder itself.
    pub dir: String,
    /// Variables. The machine logs their names, never their values.
    pub env: BTreeMap<String, String>,
    /// Outside the sandbox. The owner approves each command.
    pub host: bool,
    /// Logins of the machine that the command can use without seeing the key.
    pub logins: Vec<String>,
    /// The input.
    pub stdin: Input,
    /// How long the program lives on without a connection. Zero: it ends with
    /// the connection. `None`: a week.
    pub keep: Option<Duration>,
    /// Stops the program after this time. Zero: never.
    pub timeout: Duration,
    /// Starts it again when the machine restarts, so only for what may run twice.
    /// An agent goes on with its talk. The new session has
    /// [`SessionInfo::replaces`]. Not with an input. It fails with
    /// [`ErrorCode::Unavailable`] when nothing there could do it.
    pub restart: bool,
    /// Your own id for the session: 16 to 64 random hex digits. Starting the
    /// same twice, because you don't know if it worked, starts one program.
    pub id: String,
}

/// hop counts whole seconds, and 0 has a meaning of its own. So a part of a
/// second counts as one. The limit of 68 years is for `Duration::MAX`, because
/// hop would take too large numbers for the past.
fn seconds(time: Duration) -> u64 {
    let part = u64::from(time.subsec_nanos() > 0);
    time.as_secs().saturating_add(part).min(i32::MAX as u64)
}

/// A paired machine.
#[derive(Clone, Debug)]
pub struct Machine {
    hop: Hop,
    name: String,
}

impl Machine {
    /// Its name on this computer.
    pub fn name(&self) -> &str {
        &self.name
    }

    /// Its system, your rights, its limits and its load.
    pub fn info(&self) -> Result<Info, Error> {
        self.ask("info", json!({}), "")
    }

    /// Runs a command and waits for its end. An exit code that is not 0 is no
    /// error. All output is kept in memory. [`Input::Open`] is empty here.
    pub fn run(&self, command: impl Into<Command>, options: Options) -> Result<Finished, Error> {
        let session = self.open(command.into(), options)?;
        drop(session.take_stdin());
        let (mut stdout, mut stderr) = (Vec::new(), Vec::new());
        for event in session.take_output().into_iter().flatten() {
            match event {
                Event::Stdout(data) => stdout.extend(data),
                Event::Stderr(data) => stderr.extend(data),
                Event::Link(_) => {}
            }
        }
        Ok(Finished { end: session.wait()?, stdout, stderr })
    }

    /// Starts a command, and answers when the machine has started it.
    pub fn start(&self, command: impl Into<Command>, options: Options) -> Result<Session, Error> {
        self.open(command.into(), options)
    }

    /// Goes on with a session, with the output after a [`Session::position`], or
    /// all of it with 0. Whoever was attached before loses it.
    pub fn attach(&self, id: &str, from: u64) -> Result<Session, Error> {
        self.connect("attach", json!({"session": id, "from": from}), from, true)
    }

    /// Only looks at a session, and takes it from nobody. It has no input, and
    /// the machine ignores signals from here.
    pub fn watch(&self, id: &str, from: u64) -> Result<Session, Error> {
        self.connect("attach", json!({"session": id, "from": from, "watch": true}), from, false)
    }

    /// The sessions of this computer, the newest first.
    pub fn sessions(&self) -> Result<Vec<SessionInfo>, Error> {
        self.ask("sessions", json!({}), "/sessions")
    }

    /// The output so far after a position, and at most about `max` bytes if that
    /// is not 0. Does not wait for more, and takes the session from nobody.
    pub fn logs(&self, id: &str, from: u64, max: u64) -> Result<Logs, Error> {
        let fields = json!({"machine": self.name, "session": id, "from": from, "max": max});
        let (mut stdout, mut stderr) = (Vec::new(), Vec::new());
        let logs = self.hop.ask_each("logs", fields, "", |frame| {
            stdout.extend(frame.out.map(|data| data.0).unwrap_or_default());
            stderr.extend(frame.err.map(|data| data.0).unwrap_or_default());
        })?;
        Ok(Logs { stdout, stderr, ..logs })
    }

    /// Ends a session, and answers when it is over.
    pub fn stop(&self, id: &str) -> Result<(), Error> {
        self.ask("stop", json!({"session": id}), "").map(|_: Value| ())
    }

    /// What is in a folder of the shared folder. `""` is the shared folder.
    pub fn list(&self, path: &str) -> Result<Files, Error> {
        self.ask("list", json!({"path": path}), "")
    }

    /// A file in the shared folder, up to 4 MiB.
    pub fn read_file(&self, path: &str) -> Result<Vec<u8>, Error> {
        self.ask("read", json!({"path": path}), "/data").map(|data: Bytes| data.0)
    }

    /// Writes a file in the shared folder, up to 4 MiB. Makes its folders, and
    /// replaces what was there at once.
    pub fn write_file(&self, path: &str, data: impl AsRef<[u8]>) -> Result<(), Error> {
        let data = base64::encode(data.as_ref());
        self.ask("write", json!({"path": path, "data": data}), "").map(|_: Value| ())
    }

    fn ask<T: DeserializeOwned>(
        &self,
        op: &str,
        mut fields: Value,
        part: &str,
    ) -> Result<T, Error> {
        fields["machine"] = self.name.as_str().into();
        self.hop.ask(op, fields, part)
    }

    fn open(&self, command: Command, options: Options) -> Result<Session, Error> {
        let has_stdin = !matches!(options.stdin, Input::Empty);
        let (what, value) = match command.0 {
            What::Arguments(arguments) => ("command", json!(arguments)),
            What::Agent(agent) => ("agent", json!(agent)),
        };
        let fields = json!({
            what: value, "logins": options.logins, "dir": options.dir, "env": options.env, "host": options.host,
            "input": has_stdin, "keep": seconds(options.keep.unwrap_or(KEEP_LOST)),
            "timeout": seconds(options.timeout), "restart": options.restart, "id": options.id,
        });
        let session = self.connect("start", fields, 0, has_stdin)?;
        if let Input::Data(data) = options.stdin
            && let Some(mut stdin) = session.take_stdin()
        {
            // Ends when the program has all of it, or with the session.
            thread::spawn(move || stdin.write_all(&data));
        }
        Ok(session)
    }

    fn connect(
        &self,
        op: &str,
        mut fields: Value,
        from: u64,
        has_stdin: bool,
    ) -> Result<Session, Error> {
        fields["machine"] = self.name.as_str().into();
        let (process, mut frames) = Process::start(&self.hop, op, fields)?;
        let (id, chosen) = loop {
            let frame = frames.next()?;
            if let Some(id) = frame.session {
                break (id, frame.machine);
            }
        };
        // A selector as the name chose a machine, which all that follows is for.
        let on = chosen.map_or_else(|| self.clone(), |name| self.hop.machine(name));
        Ok(Session::new(id, on, process, frames, from, has_stdin))
    }
}

/// What [`Machine::run`] gives.
#[derive(Clone, Debug)]
#[non_exhaustive]
pub struct Finished {
    /// How it ended.
    pub end: End,
    /// All bytes of standard output. `String::from_utf8_lossy` makes text of it.
    pub stdout: Vec<u8>,
    /// All bytes of standard error.
    pub stderr: Vec<u8>,
}

/// What [`Machine::logs`] gives.
#[derive(Clone, Debug, Deserialize)]
#[non_exhaustive]
pub struct Logs {
    /// The session.
    pub session: SessionInfo,
    /// Bytes of standard output.
    #[serde(skip)]
    pub stdout: Vec<u8>,
    /// Bytes of standard error.
    #[serde(skip)]
    pub stderr: Vec<u8>,
    /// For the next [`Machine::logs`].
    #[serde(rename = "pos")]
    pub position: u64,
}

/// What [`Hop::version`] gives.
#[derive(Clone, Debug, Default, Deserialize)]
#[serde(default)]
#[non_exhaustive]
pub struct Version {
    /// The version of hop.
    pub version: String,
    /// The versions of the protocol that it speaks.
    pub protocol: Vec<u32>,
}

/// One of [`Hop::machines`].
#[derive(Clone, Debug, Default, Deserialize)]
#[serde(default)]
#[non_exhaustive]
pub struct MachineEntry {
    /// For [`Hop::machine`].
    pub name: String,
    /// An IP, a domain or a Tailscale name.
    pub address: String,
    /// The port of SSH.
    pub port: u16,
    /// The user there.
    pub user: String,
    /// More addresses of the same machine, as host:port.
    pub also: Vec<String>,
    /// When it last answered this computer, as in RFC 3339. Empty if it never did.
    pub seen: String,
}

/// What [`Machine::info`] gives.
#[derive(Clone, Debug, Default, Deserialize)]
#[serde(default)]
#[non_exhaustive]
pub struct Info {
    /// How the machine calls itself.
    pub name: String,
    /// `linux` or `darwin`.
    pub system: String,
    /// Such as `amd64` or `arm64`.
    pub arch: String,
    /// The version of hop there.
    pub hop: String,
    /// `read-only`, `sandbox` or `host`.
    pub mode: String,
    /// Whether the sandbox has a network.
    pub network: bool,
    /// What it can reach without network.
    pub hosts: Vec<String>,
    /// Agents that are ready to work.
    pub logins: Vec<String>,
    /// The path of the shared folder.
    pub folder: String,
    /// What else the sandbox can read.
    pub read: Vec<String>,
    /// Why there is no sandbox. Empty when there is one.
    pub sandbox: String,
    /// How many sessions of this computer run now.
    pub sessions: u32,
    /// The limits for this computer.
    pub limits: Limits,
    /// For people.
    pub load: String,
    /// 0 when unknown.
    pub cores: u32,
    /// The load of the last minute for each core: 1 is all in use.
    pub busy: Option<f64>,
    /// Bytes, or 0 when unknown. In a container, its share.
    pub memory: u64,
    /// Bytes that are left of it.
    pub free: u64,
    /// What it has too little of: `memory`, `processor` or nothing.
    pub overload: String,
    /// The requests and features it knows, such as `watch`. Empty with an older hop.
    pub can: Vec<String>,
}

/// The limits in [`Info`].
#[derive(Clone, Debug, Default, Deserialize)]
#[serde(default)]
#[non_exhaustive]
pub struct Limits {
    /// How many sessions can run at once. 0 is no limit, here and below.
    pub sessions: u32,
    /// How long one can run.
    #[serde(rename = "seconds", deserialize_with = "from_seconds")]
    pub time: Duration,
    /// How many bytes one can write.
    pub output: u64,
    /// How many bytes of memory one can have. A machine leaves some for itself, so
    /// this is often not 0.
    pub memory: u64,
    /// How many processes one can have.
    pub processes: u32,
}

fn from_seconds<'de, D: Deserializer<'de>>(value: D) -> Result<Duration, D::Error> {
    u64::deserialize(value).map(Duration::from_secs)
}

words! {
    /// The state of a session.
    SessionState {
        /// It starts just now.
        Starting = "starting",
        /// It runs.
        Running = "running",
        /// It is over.
        Ended = "ended",
        /// The machine restarted, or hop was killed there.
        Lost = "lost",
    }
}

/// One of [`Machine::sessions`].
#[derive(Clone, Debug, Default, Deserialize)]
#[serde(default)]
#[non_exhaustive]
pub struct SessionInfo {
    /// For [`Machine::attach`].
    pub id: String,
    /// The arguments, with the program first.
    pub command: Vec<String>,
    /// The full path of the folder.
    pub dir: String,
    /// Whether it runs outside the sandbox.
    pub host: bool,
    /// What it does now.
    pub state: SessionState,
    /// How it ended, if it did.
    pub end: Option<End>,
    /// When it started, as in RFC 3339.
    pub started: String,
    /// When it ended, as in RFC 3339.
    pub ended: Option<String>,
    /// The agent that works in place of a command, or empty.
    pub agent: String,
    /// What the agent has to do.
    pub task: String,
    /// The git branch of the agent, if it has its own.
    pub branch: String,
    /// The id that the agent gave its talk, or empty if it is not known.
    pub talk: String,
    /// The session whose place it took after a restart of the machine, or empty.
    pub replaces: String,
    /// What its processes take, while it lives.
    pub uses: Option<Uses>,
}

/// What the processes of a session take now.
#[derive(Clone, Debug, Default, Deserialize)]
#[serde(default)]
#[non_exhaustive]
pub struct Uses {
    /// Bytes, without what programs share.
    pub memory: u64,
    /// How many there are.
    pub processes: u32,
}

/// What [`Machine::list`] gives.
#[derive(Clone, Debug, Default, Deserialize)]
#[serde(default)]
#[non_exhaustive]
pub struct Files {
    /// Sorted by name.
    pub files: Vec<File>,
    /// There are more than hop lists.
    pub more: bool,
}

words! {
    /// What a [`File`] is.
    FileKind {
        /// A normal file.
        File = "file",
        /// A folder.
        Folder = "folder",
        /// A symbolic link.
        Link = "link",
    }
}

/// One of [`Files`].
#[derive(Clone, Debug, Default, Deserialize)]
#[serde(default)]
#[non_exhaustive]
pub struct File {
    /// Without its folder.
    pub name: String,
    /// What it is.
    pub kind: FileKind,
    /// In bytes.
    pub size: u64,
    /// When it changed, as in RFC 3339.
    pub modified: String,
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn times_are_rounded_up() {
        let given = [(0, 0), (1, 1), (500, 1), (1000, 1), (1001, 2)];
        for (millis, whole) in given {
            assert_eq!(seconds(Duration::from_millis(millis)), whole);
        }
        assert_eq!(seconds(Duration::MAX), 2_147_483_647);
    }

    fn arguments(command: impl Into<Command>) -> Vec<String> {
        match command.into().0 {
            What::Arguments(arguments) => arguments,
            What::Agent(agent) => panic!("{agent:?}"),
        }
    }

    #[test]
    fn text_is_for_the_shell_and_a_list_is_not() {
        assert_eq!(arguments("a b"), ["/bin/sh", "-c", "a b"]);
        assert_eq!(arguments(["a b", ""]), ["a b", ""]);
        assert_eq!(arguments(vec!["a".to_owned()]), ["a"]);
    }
}
