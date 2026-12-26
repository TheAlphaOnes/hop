//! Alone in its program, because it counts threads and child processes.
#![cfg(unix)]

use std::{
    env, fs,
    io::Write,
    os::unix::fs::PermissionsExt,
    process::{self, Command},
    thread,
    time::{Duration, Instant},
};

use hop_client::{Hop, Input, Options, Session};

fn ps(arguments: &[&str]) -> Vec<String> {
    let output = Command::new("ps").args(arguments).output().unwrap();
    String::from_utf8_lossy(&output.stdout).lines().map(str::to_owned).collect()
}

/// Also those that ended and that nobody waited for.
fn children() -> Vec<String> {
    let own = process::id().to_string();
    let mut all = ps(&["-axo", "ppid=,stat=,command="]);
    all.retain(|line| line.split_whitespace().next() == Some(&own) && !line.contains("ps -axo"));
    all
}

fn threads() -> usize {
    match fs::read_dir("/proc/self/task") {
        Ok(tasks) => tasks.count(),
        Err(_) => ps(&["-M", "-p", &process::id().to_string()]).len(),
    }
}

/// Leaves in different ways. Each must be quick, and leave nothing behind.
fn check(start: impl Fn() -> Session) {
    let before = threads();
    let quick = |leave: &mut dyn FnMut()| {
        let start = Instant::now();
        leave();
        assert!(start.elapsed() < Duration::from_millis(200), "{:?}", start.elapsed());
    };
    let mut session = Some(start());
    assert_eq!(children().len(), 1);
    quick(&mut || drop(session.take()));

    // While the output and the input are still in use elsewhere.
    let session = start();
    let (mut stdin, output) = (session.take_stdin().unwrap(), session.take_output().unwrap());
    let reader = thread::spawn(move || output.count());
    let writer = thread::spawn(move || while stdin.write_all(&[0; 100_000]).is_ok() {});
    thread::sleep(Duration::from_millis(300));
    let mut session = Some(session);
    quick(&mut || drop(session.take()));
    reader.join().unwrap();
    writer.join().unwrap();

    // While a thread of the SDK reads for somebody who no longer waits.
    let session = start();
    assert!(session.wait_timeout(Duration::from_millis(50)).is_none());
    let mut session = Some(session);
    quick(&mut || drop(session.take()));

    let deadline = Instant::now() + Duration::from_secs(4);
    while !children().is_empty() || threads() > before {
        let left = (children(), threads());
        assert!(Instant::now() < deadline, "left behind: {left:?}, before {before} threads");
        thread::sleep(Duration::from_millis(50));
    }
}

#[test]
fn nothing_stays_behind() {
    // A hop that does not even notice that its input closed.
    let folder = env::temp_dir().join(format!("hop-client-leave-{}", process::id()));
    fs::create_dir(&folder).unwrap();
    let program = folder.join("hop");
    let script = "#!/bin/sh\nread -r x\necho '{\"v\":1,\"session\":\"00\"}'\nexec sleep 20\n";
    fs::write(&program, script).unwrap();
    fs::set_permissions(&program, fs::Permissions::from_mode(0o755)).unwrap();
    let machine = Hop { program, home: None }.machine("box");
    let options = || Options { stdin: Input::Open, ..Options::default() };
    check(|| machine.start(["x"], options()).unwrap());
    fs::remove_dir_all(&folder).unwrap();

    let (Some(program), Some(home)) = (env::var_os("HOP_BIN"), env::var_os("HOP_HOME")) else {
        let _ = writeln!(std::io::stderr(), "SKIPPED: use ../testing/machine.sh cargo test");
        return;
    };
    let machine = Hop { program: program.into(), home: Some(home.into()) }.machine("box");
    check(|| machine.start(["sleep", "20"], options()).unwrap());
    // The machine still has them, because leaving is not stopping.
    let mut running = machine.sessions().unwrap();
    running.retain(|session| session.end.is_none());
    assert_eq!(running.len(), 3);
    running.iter().for_each(|session| machine.stop(&session.id).unwrap());
}
