//! Against scripts that play a hop which does what the real one should not.
#![cfg(unix)]

use std::{
    env, fs,
    io::Write,
    path::PathBuf,
    process,
    sync::{
        Arc,
        atomic::{AtomicU32, Ordering},
    },
    thread,
    time::{Duration, Instant},
};

use hop_client::{EndReason, Error, ErrorCode, Event, Hop, Input, Machine, News, Options, Session};

/// Ends with its folder.
struct Fake {
    folder: PathBuf,
}

impl Fake {
    /// The script reads the request first.
    fn new(script: &str) -> Self {
        static COUNT: AtomicU32 = AtomicU32::new(0);
        let name = format!("hop-client-{}-{}", process::id(), COUNT.fetch_add(1, Ordering::SeqCst));
        let folder = env::temp_dir().join(name);
        fs::create_dir(&folder).unwrap();
        let script = format!(
            "#!/bin/sh\nread -r request\nprintf '%s\\n' \"$*\" \"$request\" >\"$0.got\"\n{script}\n"
        );
        // Linux starts no file that is open for writing. If this process wrote it, a program that
        // another test starts at that moment could hold it open.
        let write = r#"printf %s "$1" >"$0" && chmod 755 "$0""#;
        let mut shell = process::Command::new("/bin/sh");
        shell.args(["-c", write]).arg(folder.join("hop")).arg(script);
        assert!(shell.status().unwrap().success());
        Self { folder }
    }

    fn hop(&self) -> Hop {
        Hop { program: self.folder.join("hop"), home: None }
    }

    fn machine(&self) -> Machine {
        self.hop().machine("box")
    }

    fn start(&self) -> Session {
        let options = Options { stdin: Input::Open, ..Options::default() };
        self.machine().start(["agent"], options).unwrap()
    }

    fn got(&self) -> String {
        fs::read_to_string(self.folder.join("hop.got")).unwrap()
    }
}

impl Drop for Fake {
    fn drop(&mut self) {
        let _ = fs::remove_dir_all(&self.folder);
    }
}

const HELLO: &str = r#"echo '{"v":1,"session":"9f2c41d07ab35e18"}'"#;

fn out(text: &str) -> Event {
    Event::Stdout(text.into())
}

#[test]
fn what_is_unknown_is_ignored() {
    let fake = Fake::new(&format!(
        "{}\n{HELLO}\n{}",
        r#"echo '{"weather":"nice"}'; echo '{}'"#,
        r#"echo '{"new":[1],"out":"aGk=","pos":7,"more":{"a":null}}'
        echo '{"link":"slow"}'; echo '{"took":3}'
        echo '{"end":{"reason":"bored","code":3,"since":1},"pos":7}'"#
    ));
    let session = fake.start();
    assert_eq!(session.take_output().unwrap().collect::<Vec<_>>(), [out("hi")]);
    let end = session.wait().unwrap();
    assert_eq!((end.reason, end.code), (EndReason::Other("bored".into()), 3));
    assert_eq!(session.position(), 7);
}

#[test]
fn errors_keep_what_the_sdk_does_not_know() {
    let fake = Fake::new(
        r#"echo '{"error":{"code":"too_late","message":"Go to bed.","approval":"5b8e","x":1}}'"#,
    );
    let error = fake.machine().info().unwrap_err();
    assert_eq!(*error.code(), ErrorCode::Other("too_late".into()), "{error}");
    assert_eq!((error.code().as_str(), error.message()), ("too_late", "Go to bed."));
    assert_eq!(error.approval(), Some("5b8e"));
    let error: Box<dyn std::error::Error> = Box::new(error);
    assert_eq!(error.to_string(), "Go to bed. (too_late)");
}

#[test]
fn the_request() {
    let fake =
        Fake::new(&format!("{HELLO}\necho '{{\"end\":{{\"reason\":\"exit\",\"code\":0}}}}'"));
    let options = Options {
        keep: Some(Duration::from_millis(500)),
        timeout: Duration::from_millis(1500),
        ..Options::default()
    };
    let home = fake.folder.join("a home");
    let machine = Hop { home: Some(home.clone()), ..fake.hop() }.machine("box");
    machine.run("a | b", options).unwrap();
    let got = fake.got();
    let (arguments, request) = got.split_once('\n').unwrap();
    assert_eq!(arguments, format!("--home {} api", home.display()));
    let request: serde_json::Value = serde_json::from_str(request).unwrap();
    assert_eq!(request["command"], serde_json::json!(["/bin/sh", "-c", "a | b"]));
    assert_eq!((&request["v"], &request["op"]), (&1.into(), &"start".into()));
    assert_eq!((&request["keep"], &request["timeout"]), (&1.into(), &2.into()));
    assert_eq!(request["input"], false);
    machine.run(["a"], Options::default()).unwrap();
    assert!(fake.got().contains("\"keep\":604800"));
    machine.start(["a"], Options::default()).unwrap();
    assert!(fake.got().contains("\"keep\":604800"));
}

fn hop_failed(error: &Error, text: &str) {
    assert_eq!(*error.code(), ErrorCode::HopFailed, "{error}");
    assert!(error.message().contains(text), "{error}");
}

#[test]
fn a_missing_hop() {
    let hop = Hop { program: "/no/such/hop".into(), home: None };
    hop_failed(&hop.version().unwrap_err(), "/no/such/hop");
    hop_failed(&hop.machine("x").start(["a"], Options::default()).err().unwrap(), "start");
}

#[test]
fn broken_lines() {
    for line in [
        "hello",
        r#"{"out":"aGk="#,
        r#"{"out":"aGk","pos":1}"#,
        r#"{"out":5,"pos":1}"#,
        r#"{"end":"now"}"#,
        "",
        "7",
    ] {
        // It goes on, so nobody may wait for its end.
        let fake = Fake::new(&format!("{HELLO}\necho '{line}'\nexec sleep 20"));
        let session = fake.start();
        assert_eq!(session.take_output().unwrap().next(), None);
        hop_failed(&session.wait().unwrap_err(), "broken line");
    }
    let fake =
        Fake::new(&format!("{HELLO}\nhead -c 9000000 /dev/zero | tr '\\0' ' '\nexec sleep 20"));
    hop_failed(&fake.start().wait().unwrap_err(), "too long");
    hop_failed(
        &Fake::new("echo '{\"ok\":{\"name\":[]}}'").hop().add("x", None).unwrap_err(),
        "answer",
    );
}

#[test]
fn a_hop_that_crashes_in_the_middle() {
    // "one\ntw" and then the pieces of a panic, more than a pipe can hold.
    let fake = Fake::new(&format!(
        "{HELLO}\n{}",
        r#"echo '{"out":"b25lCnR3","pos":11}'
        head -c 200000 /dev/zero | tr '\0' x >&2; echo "panic: ouch" >&2; exit 2"#
    ));
    let session = Arc::new(fake.start());
    let mut stdin = session.take_stdin().unwrap();
    let writer = thread::spawn(move || stdin.write_all(&vec![0; 1 << 20]));
    let waiter = thread::spawn({
        let session = session.clone();
        move || session.wait()
    });
    // The half line is not given as one, and the position says so.
    let lines: Vec<_> =
        session.take_output().map(|output| output.lines().collect()).unwrap_or_default();
    if !lines.is_empty() {
        assert_eq!(lines, [Event::Stdout("one".to_owned())]);
    }
    assert_eq!(session.position(), 0);
    let error = waiter.join().unwrap().unwrap_err();
    hop_failed(&error, "panic: ouch");
    assert!(error.message().len() < 5000);
    assert!(writer.join().unwrap().is_err());
    assert!(session.signal(hop_client::Signal::Interrupt).is_err());

    hop_failed(&Fake::new("echo oops >&2; exit 1").machine().info().unwrap_err(), "oops");
    hop_failed(&Fake::new("printf '{\"ok\":{}}'").machine().stop("x").unwrap_err(), "too early");
}

#[test]
fn text_is_not_cut_inside_a_character() {
    // "é\r\n", cut in the middle of the letter, and "ü" without an end.
    let fake = Fake::new(&format!(
        "{HELLO}\n{}",
        r#"echo '{"out":"YcM=","pos":1}'; echo '{"err":"eA==","pos":2}'
        echo '{"out":"qQ0KCsO8","pos":3}'; echo '{"end":{"reason":"exit","code":0},"pos":3}'"#
    ));
    let session = fake.start();
    let mut lines = session.take_output().unwrap().lines();
    assert_eq!(lines.next(), Some(Event::Stdout("aé".into())));
    assert_eq!(lines.position(), 0);
    let rest: Vec<_> = lines.by_ref().collect();
    let text = |text: &str| text.to_owned();
    assert_eq!(rest, [Event::Stdout(text("")), Event::Stdout(text("ü")), Event::Stderr(text("x"))]);
    assert_eq!(lines.position(), 3);
}

#[test]
fn output_that_nobody_reads() {
    // More than all pipes hold. The script notes when it got rid of it.
    let script = format!(
        "{HELLO}\n{}",
        r#"i=0; while [ $i -lt 3000 ]; do echo '{"err":"MDEyMzQ1Njc4OTAxMjM0NTY3ODkwMTIzNDU2Nzg5","pos":5}'; i=$((i+1)); done
        echo done >"$0.done"; echo '{"end":{"reason":"exit","code":0},"pos":5}'"#
    );
    let fake = Fake::new(&script);
    let session = fake.start();
    let output = session.take_output().unwrap();
    assert!(session.wait_timeout(Duration::from_millis(500)).is_none());
    assert!(!fake.folder.join("hop.done").exists(), "somebody read it into memory");
    // Who waits is helped as soon as the output is dropped, and gets the end.
    thread::scope(|scope| {
        let waiter = scope.spawn(|| session.wait());
        drop(output);
        assert!(waiter.join().unwrap().unwrap().success());
    });
    // It was thrown away, so this program did not get it.
    assert_eq!(session.position(), 0);
    assert!(session.take_output().is_none());
}

#[test]
fn a_hop_that_is_gone_ends_the_wait_also_when_nobody_reads() {
    let fake = Fake::new(&format!(
        "{HELLO}\n{}",
        r#"echo '{"out":"aGk=","pos":7}'; echo '{"end":{"reason":"exit","code":4},"pos":7}'"#
    ));
    let session = fake.start();
    let mut output = session.take_output().unwrap();
    assert_eq!(session.wait().unwrap().code, 4);
    // Nothing is lost by that.
    assert_eq!((session.position(), output.next()), (0, Some(out("hi"))));
    assert_eq!((session.position(), output.next()), (7, None));
}

#[test]
fn detach_ends_every_wait() {
    let fake = Fake::new(&format!("{HELLO}\ncat >/dev/null"));
    let session = fake.start();
    let mut output = session.take_output().unwrap();
    let start = Instant::now();
    thread::scope(|scope| {
        let reader = scope.spawn(move || output.next());
        let waiter = scope.spawn(|| session.wait());
        thread::sleep(Duration::from_millis(100));
        session.detach();
        assert_eq!(*waiter.join().unwrap().unwrap_err().code(), ErrorCode::Detached);
        assert_eq!(reader.join().unwrap(), None);
    });
    assert!(start.elapsed() < Duration::from_secs(1), "{:?}", start.elapsed());
    assert!(session.take_stdin().unwrap().write_all(b"x").is_err());
    assert_eq!(*session.wait().unwrap_err().code(), ErrorCode::Detached);
}

fn told(news: &Result<News, Error>) -> String {
    match news {
        Ok(News::State { machine, .. }) => format!("{machine} state"),
        Ok(News::Link { machine, link }) => format!("{machine} {link:?}"),
        Ok(News::Approval { machine, approval }) => format!("{machine} {}", approval.id),
        Ok(News::Error { machine, error }) => format!("{machine} {}", error.code()),
        Ok(other) => format!("{other:?}"),
        Err(error) => format!("end {}", error.code()),
    }
}

#[test]
fn news_and_errors_of_one_machine_or_of_all() {
    let fake = Fake::new(
        r#"echo '{"machine":"box","event":{"type":"weather"}}'
        echo '{"machine":"box","event":{"type":"state","sessions":[],"approvals":[],"new":1}}'
        echo '{"machine":"box","link":"shaky"}'; echo '{"machine":"box","link":"lost"}'
        echo '{"machine":"pi","error":{"code":"no_access","message":"revoked"}}'
        echo '{"machine":"box","event":{"type":"approval","approval":{"id":"5b8e02c1","command":["x"]}}}'
        echo '{"error":{"code":"no_access","message":"all are gone"}}'"#,
    );
    let all: Vec<_> = fake.hop().watch(&[]).unwrap().map(|news| told(&news)).collect();
    assert_eq!(all, ["box state", "box Lost", "pi no_access", "box 5b8e02c1", "end no_access"]);
    assert!(fake.got().contains("\"op\":\"watch\""));
}

#[test]
fn dropping_a_watch_ends_hop() {
    let fake = Fake::new(
        r#"echo '{"machine":"box","event":{"type":"state","sessions":[],"approvals":[]}}'
        cat >/dev/null; echo done >"$0.done""#,
    );
    let mut watch = fake.hop().watch(&["box"]).unwrap();
    assert_eq!(told(&watch.next().unwrap()), "box state");
    drop(watch);
    let deadline = Instant::now() + Duration::from_secs(5);
    while !fake.folder.join("hop.done").exists() {
        assert!(Instant::now() < deadline, "hop goes on");
        thread::sleep(Duration::from_millis(10));
    }
}

#[test]
fn a_session_knows_the_machine_that_a_selector_chose() {
    let fake = Fake::new(
        r#"case $request in
        *'"op":"stop"'*'"machine":"pi"'* | *'"machine":"pi"'*'"op":"stop"'*) echo '{"ok":{}}' ;;
        *'"op":"stop"'*) echo '{"error":{"code":"not_found","message":"wrong machine"}}' ;;
        *) echo '{"v":1,"session":"9f2c41d07ab35e18","machine":"pi"}'
           echo '{"end":{"reason":"exit","code":0}}' ;;
        esac"#,
    );
    let session = fake.hop().machine("@any").start("x", Options::default()).unwrap();
    assert_eq!(session.machine(), "pi");
    session.wait().unwrap();
    session.stop().unwrap();
}

/// The error output of hop is over while `wait` waits, so two threads look for the end.
#[test]
fn the_end_counts_whoever_reads_it() {
    let fake = Fake::new(&format!(
        "{HELLO}\nsleep 0.05\nexec 2>&-\nsleep 0.05\n{}",
        r#"echo '{"end":{"reason":"exit","code":0}}'"#
    ));
    for _ in 0..10 {
        let session = fake.machine().start(["agent"], Options::default()).unwrap();
        assert!(session.wait().unwrap().success());
    }
}
