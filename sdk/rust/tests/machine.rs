//! Against the real hop: `../testing/machine.sh cargo test`.

use std::{
    env, fs,
    io::{BufRead, BufReader, Read, Write},
    net::{Shutdown, TcpListener, TcpStream},
    path::{Path, PathBuf},
    process::Command,
    sync::{
        Arc, Mutex,
        atomic::{AtomicBool, Ordering},
    },
    thread,
    time::{Duration, Instant},
};

use hop_client::{
    Agent, EndReason, ErrorCode, Event, FileKind, Hop, Input, Lines, Link, Machine, News, Options,
    Session, SessionState, Signal,
};

fn hop() -> Option<Hop> {
    let Some(home) = env::var_os("HOP_HOME") else {
        // Not eprintln, which cargo hides when a test passes.
        let _ = writeln!(std::io::stderr(), "SKIPPED: use ../testing/machine.sh cargo test");
        return None;
    };
    let program = env::var_os("HOP_BIN").expect("HOP_BIN");
    Some(Hop { program: program.into(), home: Some(home.into()) })
}

fn machine() -> Option<Machine> {
    Some(hop()?.machine("box"))
}

/// For tests that change or copy the list of machines.
static MACHINES: Mutex<()> = Mutex::new(());

/// What the owner does on the machine.
fn owner(arguments: &[&str]) -> String {
    let mut command = Command::new(env::var_os("HOP_BIN").unwrap());
    let output = command.arg("--home").arg(env::var_os("HOP_TARGET").unwrap()).args(arguments);
    let output = output.output().unwrap();
    assert!(output.status.success(), "{}", String::from_utf8_lossy(&output.stderr));
    String::from_utf8(output.stdout).unwrap()
}

fn open() -> Options {
    Options { stdin: Input::Open, ..Options::default() }
}

/// Bytes with no pattern that a mistake could hide in.
fn noise(length: usize) -> Vec<u8> {
    let mut x = 1_u32;
    let next = |_| {
        x ^= x << 13;
        x ^= x >> 17;
        x ^= x << 5;
        x as u8
    };
    (0..length).map(next).collect()
}

fn lines(session: &Session) -> Lines {
    session.take_output().unwrap().lines()
}

fn stdout(text: &str) -> Option<Event<String>> {
    Some(Event::Stdout(text.to_owned()))
}

#[test]
fn run_gives_bytes_and_the_exit_code() {
    let Some(machine) = machine() else { return };
    let done = machine.run(r"printf 'a\000\377\n'; printf '\376b' >&2; exit 7", Options::default());
    let done = done.unwrap();
    assert_eq!((done.end.reason.clone(), done.end.code), (EndReason::Exit, 7));
    assert!(!done.end.success());
    assert_eq!((&done.stdout[..], &done.stderr[..]), (&b"a\0\xff\n"[..], &b"\xfeb"[..]));
}

#[test]
fn arguments_dir_and_env_arrive_as_they_are() {
    let Some(machine) = machine() else { return };
    let given = ["a b", "", "'\"`\\", "$HOME $(id)", "日本語 ελληνικά 🦘", "*", "-n", "new\nline"];
    let mut command = vec!["printf", "[%s]"];
    command.extend(given);
    let done = machine.run(command, Options::default()).unwrap();
    let expected: String = given.iter().map(|argument| format!("[{argument}]")).collect();
    assert_eq!(String::from_utf8(done.stdout).unwrap(), expected);

    machine.write_file("folder with space/x", "").unwrap();
    let options = Options {
        dir: "folder with space".into(),
        env: [("GREETING".into(), "ὦ $x '\"".into())].into(),
        ..Options::default()
    };
    let done = machine.run("pwd; printf %s \"$GREETING\"", options).unwrap();
    let text = String::from_utf8(done.stdout).unwrap();
    assert!(text.ends_with("/folder with space\nὦ $x '\""), "{text:?}");
}

#[test]
fn five_megabytes_come_back_the_same() {
    let Some(machine) = machine() else { return };
    let data = noise(5 << 20);
    let options = Options { stdin: Input::Data(data.clone()), ..Options::default() };
    let done = machine.run(["cat"], options).unwrap();
    assert!(done.end.success());
    assert!(done.stdout == data, "got {} bytes", done.stdout.len());
}

#[test]
fn a_program_that_never_reads_still_ends() {
    let Some(machine) = machine() else { return };
    let options = Options { stdin: Input::Data(vec![7; 5 << 20]), ..Options::default() };
    assert_eq!(machine.run("sleep 0.3; exit 6", options).unwrap().end.code, 6);

    // The same with a writer of our own. The end sets it free, but not at once: what it
    // writes just then can still go into the pipe, and nobody reads that.
    let session = machine.start("sleep 0.3; exit 6", open()).unwrap();
    let mut stdin = session.take_stdin().unwrap();
    let writer = thread::spawn(move || {
        loop {
            if let Err(error) = stdin.write_all(&[7; 100_000]) {
                return error;
            }
        }
    });
    assert_eq!(session.wait().unwrap().code, 6);
    assert_eq!(writer.join().unwrap().kind(), std::io::ErrorKind::BrokenPipe);
}

#[test]
fn files() {
    let Some(machine) = machine() else { return };
    let data = noise(300_000);
    machine.write_file("files/deep/ä b.bin", &data).unwrap();
    machine.write_file("files/empty", "").unwrap();
    assert!(machine.read_file("files/deep/ä b.bin").unwrap() == data);
    assert_eq!(machine.read_file("files/empty").unwrap(), b"");
    let list = machine.list("files").unwrap();
    let seen: Vec<_> = list.files.iter().map(|file| (&file.name[..], &file.kind)).collect();
    assert_eq!(seen, [("deep", &FileKind::Folder), ("empty", &FileKind::File)]);
    assert_eq!(machine.list("files/deep").unwrap().files[0].size, 300_000);
    assert!(!list.more);
    for error in [machine.read_file("files/no").unwrap_err(), machine.list("no").unwrap_err()] {
        assert_eq!(*error.code(), ErrorCode::NotFound, "{error}");
    }
}

#[test]
fn a_session_is_found_again_without_a_byte_lost_or_twice() {
    let Some(machine) = machine() else { return };
    // Many small writes, on both outputs, over some seconds. The pauses keep them
    // apart: about 160 pieces, and the visits below wait for 70.
    let count = "i=0; while [ $i -lt 400 ]; do echo $i; echo e$i >&2; i=$((i+1)); [ $((i%5)) = 0 ] && sleep 0.02; done; read x; echo $x";
    let mut session = machine.start(count, open()).unwrap();
    let id = session.id().to_owned();
    let (mut out, mut err, mut visits) = (Vec::new(), Vec::new(), 0);
    loop {
        visits += 1;
        let mut output = session.take_output().unwrap();
        for event in output.by_ref().take(7 * visits) {
            match event {
                Event::Stdout(data) => out.extend(data),
                Event::Stderr(data) => err.extend(data),
                Event::Link(link) => panic!("{link:?}"),
            }
        }
        if visits == 5 {
            session.take_stdin().unwrap().write_all(b"the end\n").unwrap();
            for event in output {
                match event {
                    Event::Stdout(data) => out.extend(data),
                    Event::Stderr(data) => err.extend(data),
                    Event::Link(link) => panic!("{link:?}"),
                }
            }
            break;
        }
        // What hop sent and nobody took must come again.
        let position = session.position();
        drop(session);
        session = hop().unwrap().machine("box").attach(&id, position).unwrap();
        assert_eq!((session.id(), session.position()), (&id[..], position));
    }
    assert!(session.wait().unwrap().success());
    let numbers = |before: &str| (0..400).map(|i| format!("{before}{i}\n")).collect::<String>();
    assert_eq!(String::from_utf8(out).unwrap(), numbers("") + "the end\n");
    assert_eq!(String::from_utf8(err).unwrap(), numbers("e"));
}

/// Like an app that runs agents: it writes JSON lines and reads them on a thread,
/// and other threads wait and stop.
#[test]
fn an_agent_that_speaks_json_lines() {
    let Some(machine) = machine() else { return };
    let agent = r#"echo starting >&2; while read -r line; do echo "{\"echo\":$line}"; done; echo '{"bye":true}'"#;
    let session = Arc::new(machine.start(agent, open()).unwrap());
    let mut stdin = session.take_stdin().unwrap();
    let mut lines = lines(&session);
    let waiter = thread::spawn({
        let session = session.clone();
        move || session.wait()
    });
    assert_eq!(lines.next(), Some(Event::Stderr("starting".into())));
    let long = "long ".repeat(50_000);
    for prompt in ["\"héllo\"", &format!("\"{long}\"")] {
        stdin.write_all(format!("{prompt}\n").as_bytes()).unwrap();
        assert_eq!(lines.next(), stdout(&format!("{{\"echo\":{prompt}}}")));
        // No line waits, so all of it counts as given.
        let logs = machine.logs(session.id(), 0, 0).unwrap();
        assert_eq!((lines.position(), session.position()), (logs.position, logs.position));
    }
    assert!(session.wait_timeout(Duration::from_millis(100)).is_none());
    drop(stdin);
    assert_eq!(lines.next(), stdout("{\"bye\":true}"));
    assert_eq!(lines.next(), None);
    assert!(waiter.join().unwrap().unwrap().success());
    assert!(session.wait_timeout(Duration::ZERO).unwrap().unwrap().success());
}

#[test]
fn signal_stop_and_timeout() {
    let Some(machine) = machine() else { return };
    let polite = "trap 'echo int' INT; trap 'echo term; exit 5' TERM; echo ready; while :; do sleep 0.05; done";
    let session = machine.start(polite, Options::default()).unwrap();
    // Some shells also tell on stderr that the signal ended their sleep.
    let mut output = lines(&session).filter(|event| !matches!(event, Event::Stderr(_)));
    assert_eq!(output.next(), stdout("ready"));
    session.signal(Signal::Interrupt).unwrap();
    assert_eq!(output.next(), stdout("int"));
    session.signal(Signal::Terminate).unwrap();
    assert_eq!(output.next(), stdout("term"));
    drop(output);
    assert_eq!(session.wait().unwrap().code, 5);
    session.signal(Signal::Interrupt).unwrap(); // too late, but no error

    // Stop also works while the input is stuck.
    let session = machine.start(["sleep", "30"], open()).unwrap();
    let mut stdin = session.take_stdin().unwrap();
    let writer = thread::spawn(move || stdin.write_all(&vec![0; 8 << 20]));
    thread::sleep(Duration::from_millis(300));
    assert!(!writer.is_finished());
    session.stop().unwrap();
    assert_eq!(session.wait().unwrap().reason, EndReason::Stopped);
    assert!(writer.join().unwrap().is_err());

    // Half a second is not 0, which would mean no limit.
    let options = Options { timeout: Duration::from_millis(500), ..Options::default() };
    assert_eq!(machine.run(["sleep", "30"], options).unwrap().end.reason, EndReason::Timeout);
}

#[test]
fn leaving_while_the_input_is_stuck() {
    let Some(machine) = machine() else { return };
    let options = Options { keep: Some(Duration::from_secs(60)), ..open() };
    let session = Arc::new(machine.start(["sleep", "30"], options).unwrap());
    let mut stdin = session.take_stdin().unwrap();
    let writer = thread::spawn(move || stdin.write_all(&vec![0; 8 << 20]));
    let waiter = thread::spawn({
        let session = session.clone();
        move || session.wait()
    });
    thread::sleep(Duration::from_millis(300));
    let start = Instant::now();
    session.detach();
    assert!(start.elapsed() < Duration::from_millis(200));
    assert_eq!(*waiter.join().unwrap().unwrap_err().code(), ErrorCode::Detached);
    assert!(writer.join().unwrap().is_err());
    assert!(start.elapsed() < Duration::from_secs(4), "{:?}", start.elapsed());
    machine.stop(session.id()).unwrap();
}

#[test]
fn sessions_logs_and_watching() {
    let Some(machine) = machine() else { return };
    let options = Options { id: "00112233445566778899aabbccddeeff".into(), ..open() };
    let session = machine.start("echo one; echo two >&2; cat", options).unwrap();
    assert_eq!(session.id(), "00112233445566778899aabbccddeeff");
    let mut output = lines(&session);
    let (_, _) = (output.next().unwrap(), output.next().unwrap());

    let logs = machine.logs(session.id(), 0, 0).unwrap();
    assert_eq!((&logs.stdout[..], &logs.stderr[..]), (&b"one\n"[..], &b"two\n"[..]));
    assert_eq!((&logs.session.state, logs.position), (&SessionState::Running, session.position()));
    let some = machine.logs(session.id(), 0, 1).unwrap();
    assert!(some.position < logs.position);

    let watcher = machine.watch(session.id(), logs.position).unwrap();
    assert!(watcher.take_stdin().is_none());
    let mut stdin = session.take_stdin().unwrap();
    stdin.write_all(b"three\n").unwrap();
    assert_eq!((lines(&watcher).next(), output.next()), (stdout("three"), stdout("three")));
    drop(stdin);
    assert!(session.wait().unwrap().success());

    let all = machine.sessions().unwrap();
    let ours = all.iter().find(|other| other.id == session.id()).unwrap();
    assert_eq!((&ours.state, ours.command.len()), (&SessionState::Ended, 3));
    assert!(ours.end.as_ref().unwrap().success() && ours.ended.is_some());
    let gone = machine.attach("ffffffffffffffff", 0).err().unwrap();
    assert_eq!(*gone.code(), ErrorCode::NotFound);
}

#[test]
fn machines_and_pairing() {
    let Some(hop) = hop() else { return };
    let _guard = MACHINES.lock().unwrap();
    let version = hop.version().unwrap();
    assert!(!version.version.is_empty() && version.protocol.contains(&1));
    let info = hop.machine("box").info().unwrap();
    assert_eq!(fs::canonicalize(info.folder).unwrap(), Path::new(&env::var("HOP_FOLDER").unwrap()));
    assert!(info.sandbox.is_empty() && info.limits.sessions == 0 && info.limits.time.is_zero());

    assert!(!hop.machines().unwrap()[0].seen.is_empty());

    let unknown = hop.machine("nowhere").run(["true"], Options::default()).unwrap_err();
    assert_eq!((unknown.code(), unknown.approval()), (&ErrorCode::NotFound, None));

    let (port, folder) = (env::var("HOP_PORT").unwrap(), env::var("HOP_FOLDER").unwrap());
    let keys = Path::new(&env::var("HOP_TARGET").unwrap()).with_file_name("authorized_keys");
    let share = ["share", "--address", "127.0.0.1", "--port", &port, "--name", "other", "--dir"];
    let shared =
        owner(&[&share[..], &[&folder, "--authorized-keys", keys.to_str().unwrap()]].concat());
    let code = shared.split_whitespace().find(|word| word.starts_with("hop_")).unwrap();
    assert_eq!(hop.add(code, Some("second")).unwrap().name(), "second");
    let names = || hop.machines().unwrap().into_iter().map(|m| m.name).collect::<Vec<_>>();
    assert_eq!(names(), ["box", "second"]);
    hop.remove("second").unwrap();
    assert_eq!(names(), ["box"]);
    assert!(hop.add(code, None).is_err());
}

/// Nothing would start hop again on the machine of these tests, so it says no.
/// That shows that it was asked.
#[test]
fn a_restart_needs_somebody_who_does_it() {
    let Some(machine) = machine() else { return };
    let error = |stdin| {
        let options = Options { restart: true, stdin, ..Options::default() };
        machine.start("cat", options).err().unwrap().code().clone()
    };
    assert_eq!(error(Input::Empty), ErrorCode::Unavailable);
    assert_eq!(error(Input::Open), ErrorCode::BadRequest);
}

#[test]
fn the_owner_must_approve_what_runs_outside_the_sandbox() {
    let Some(machine) = machine() else { return };
    owner(&["mode", "host"]);
    let options = Options { host: true, ..Options::default() };
    let error = machine.run(["echo", "outside"], options.clone()).unwrap_err();
    assert_eq!(*error.code(), ErrorCode::ApprovalRequired);
    let id = error.approval().unwrap();
    assert!(!id.is_empty() && error.message().contains(id));
    assert!(owner(&["approve"]).contains(id));
    // The same command waits for the same approval.
    let again = machine.start(["echo", "outside"], options).err().unwrap();
    assert_eq!(again.approval(), Some(id));
}

/// Stands between hop and the machine, and can cut the connections.
struct Cutter {
    connections: Arc<Mutex<Vec<TcpStream>>>,
    down: Arc<AtomicBool>,
    home: PathBuf,
}

impl Cutter {
    /// A copy of the home, in which "box" is behind the cutter.
    fn new() -> Self {
        let _guard = MACHINES.lock().unwrap();
        let listener = TcpListener::bind("127.0.0.1:0").unwrap();
        let (own, port) = (listener.local_addr().unwrap().port(), env::var("HOP_PORT").unwrap());
        let from = PathBuf::from(env::var_os("HOP_HOME").unwrap());
        let home = from.with_file_name("behind-cutter");
        assert!(Command::new("cp").arg("-R").args([&from, &home]).status().unwrap().success());
        let machines = fs::read_to_string(home.join("machines.json")).unwrap();
        let machines = machines.replace(&format!("\"port\": {port}"), &format!("\"port\": {own}"));
        fs::write(home.join("machines.json"), machines).unwrap();

        let (connections, down) =
            (Arc::new(Mutex::new(Vec::new())), Arc::new(AtomicBool::new(false)));
        let cutter = Self { connections: connections.clone(), down: down.clone(), home };
        thread::spawn(move || {
            for here in listener.incoming().map_while(Result::ok) {
                if down.load(Ordering::SeqCst) {
                    continue;
                }
                let there = TcpStream::connect(format!("127.0.0.1:{port}")).unwrap();
                for (from, to) in [(&here, &there), (&there, &here)] {
                    let (mut from, mut to) = (from.try_clone().unwrap(), to.try_clone().unwrap());
                    thread::spawn(move || {
                        let _ = std::io::copy(&mut from, &mut to);
                        let _ = to.shutdown(Shutdown::Both);
                    });
                }
                connections.lock().unwrap().push(here);
            }
        });
        cutter
    }

    fn cut(&self, down: bool) {
        self.down.store(down, Ordering::SeqCst);
        for connection in self.connections.lock().unwrap().drain(..) {
            let _ = connection.shutdown(Shutdown::Both);
        }
    }
}

#[test]
fn the_link_is_lost_and_back() {
    if hop().is_none() {
        return;
    }
    let cutter = Cutter::new();
    let program = env::var_os("HOP_BIN").unwrap().into();
    let machine = Hop { program, home: Some(cutter.home.clone()) }.machine("box");
    let session = machine.start("echo a; while read x; do echo $x; done", open()).unwrap();
    let mut stdin = session.take_stdin().unwrap();
    let mut output = lines(&session);
    assert_eq!(output.next(), stdout("a"));
    assert!(session.connected());
    cutter.cut(true);
    assert_eq!(output.next(), Some(Event::Link(Link::Lost)));
    assert!(!session.connected());
    stdin.write_all(b"written without a connection\n").unwrap();
    cutter.cut(false);
    assert_eq!(output.next(), Some(Event::Link(Link::Back)));
    assert!(session.connected());
    assert_eq!(output.next(), stdout("written without a connection"));
    drop(stdin);
    assert_eq!(output.next(), None);
    assert!(session.wait().unwrap().success());

    // Without a keep, the program ends with the connection, and that is an error.
    let options = Options { keep: Some(Duration::ZERO), ..open() };
    let session = machine.start("echo a; cat", options).unwrap();
    let mut output = lines(&session);
    assert_eq!(output.next(), stdout("a"));
    cutter.cut(true);
    assert_eq!(output.next(), None);
    assert_eq!(*session.wait().unwrap_err().code(), ErrorCode::Unreachable);
}

/// The stream works with the usual tools for text, such as a `BufReader`.
#[test]
fn stdin_takes_a_buffered_writer() {
    let Some(machine) = machine() else { return };
    let session = machine.start(["cat"], open()).unwrap();
    let mut stdin = std::io::BufWriter::new(session.take_stdin().unwrap());
    for i in 0..10_000 {
        writeln!(stdin, "{i}").unwrap();
    }
    drop(stdin);
    let events = session.take_output().unwrap();
    let bytes = events.flat_map(|event| match event {
        Event::Stdout(data) => data,
        other => panic!("{other:?}"),
    });
    let mut text = Vec::new();
    BufReader::new(&bytes.collect::<Vec<u8>>()[..]).read_to_end(&mut text).unwrap();
    assert_eq!(text.lines().count(), 10_000);
}

#[test]
fn an_agent_with_a_task() {
    let Some(machine) = machine() else { return };
    assert_eq!(machine.info().unwrap().logins, ["claude"]);
    let agent = |task: &str| Agent { name: "claude".into(), task: task.into(), ..Agent::default() };
    let task = "say 'hi' $x";
    let first = Agent { model: "m1".into(), budget: 0.5, json: true, ..agent(task) };
    let done = machine.run(first, Options::default()).unwrap();
    let text = String::from_utf8(done.stdout).unwrap();
    assert!(done.end.success());
    assert!(text.contains("--model m1 --max-budget-usd 0.5 --output-format stream-json"), "{text}");
    assert!(text.ends_with(" -- say 'hi' $x\nkey hidden\n"), "{text}");
    let sessions = machine.sessions().unwrap();
    let session = sessions.iter().find(|s| s.agent == "claude" && s.task == task).unwrap();
    let more = Agent { continues: session.id.clone(), ..agent("more") };
    let more = machine.run(more, Options::default()).unwrap();
    assert!(String::from_utf8(more.stdout).unwrap().contains("--resume"));
    let login = Options { logins: vec!["claude".into()], ..Options::default() };
    let key = machine.run("echo ${ANTHROPIC_API_KEY:+key}", login).unwrap();
    assert_eq!(key.stdout, b"key\n");
    let codex = Agent { name: "codex".into(), ..agent("x") };
    let error = machine.run(codex, Options::default()).unwrap_err();
    assert_eq!(*error.code(), ErrorCode::Forbidden);
}

#[test]
fn a_watch_tells_of_a_job() {
    let Some(hop) = hop() else { return };
    let machine = hop.machine("box");
    let (mut id, mut seen) = (String::new(), Vec::new());
    for news in hop.watch(&["box"]).unwrap() {
        match news.unwrap() {
            News::State { .. } => {
                id = machine.start("exit 3", Options::default()).unwrap().id().to_owned();
            }
            News::Started { session, .. } if session.id == id => seen.push("started"),
            News::Ended { session, .. } if session.id == id => seen.push("ended"),
            _ => {}
        }
        if seen.last() == Some(&"ended") {
            break;
        }
    }
    assert_eq!(seen, ["started", "ended"]);
    let error = hop.watch(&["nothing"]).unwrap().next().unwrap().unwrap_err();
    assert_eq!(*error.code(), ErrorCode::NotFound);
}
