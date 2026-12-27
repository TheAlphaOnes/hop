//! One process of `hop api`: a request, lines in both directions, and its end.

use std::{
    collections::VecDeque,
    io::{self, BufRead, BufReader, Read, Write},
    process::{Child, ChildStdin, ChildStdout, Command, Stdio},
    sync::{Arc, Condvar, Mutex, MutexGuard, PoisonError},
    thread,
    time::{Duration, Instant},
};

use serde_json::Value;

use crate::{End, Error, ErrorCode, Hop, base64::Bytes};

const LONGEST_LINE: usize = 8 << 20;
const LONGEST_COMPLAINT: usize = 4 << 10;
/// How long hop may take to leave by itself.
const GRACE: Duration = Duration::from_secs(2);

/// Any line of hop. What it does not know is ignored.
#[derive(serde::Deserialize)]
pub struct Frame {
    pub session: Option<String>,
    pub out: Option<Bytes>,
    pub err: Option<Bytes>,
    pub pos: Option<u64>,
    pub link: Option<String>,
    pub end: Option<End>,
    pub ok: Option<Value>,
    pub error: Option<Error>,
    /// Of news, or the machine that a selector chose.
    pub machine: Option<String>,
    pub event: Option<Value>,
}

/// Dropping it leaves, like [`Process::leave`].
pub struct Process {
    stdin: Arc<Mutex<Option<ChildStdin>>>,
    child: Mutex<Option<Child>>,
    pub news: Arc<News>,
}

/// What the threads around one process tell each other.
#[derive(Default)]
pub struct News {
    state: Mutex<State>,
    pub changed: Condvar,
}

#[derive(Default)]
pub struct State {
    /// The last words of hop. They are here once it is gone.
    pub complaint: Option<String>,
    pub end: Option<Result<End, Error>>,
    pub position: u64,
    pub link_lost: bool,
    /// Somebody has the output, and reads it or drops it.
    pub output_held: bool,
    pub output_taken: bool,
    pub stdin_taken: bool,
}

/// The lines that hop sends. Nothing is read before somebody asks for it, so
/// hop waits when nobody does.
pub struct Frames {
    stdout: BufReader<ChildStdout>,
    ahead: VecDeque<Result<Frame, Error>>,
    news: Arc<News>,
}

/// No code of this crate can leave the data behind a lock half changed.
pub fn lock<T>(mutex: &Mutex<T>) -> MutexGuard<'_, T> {
    mutex.lock().unwrap_or_else(PoisonError::into_inner)
}

impl Process {
    pub fn start(hop: &Hop, op: &str, mut request: Value) -> Result<(Self, Frames), Error> {
        request["v"] = 1.into();
        request["op"] = op.into();
        let mut command = Command::new(&hop.program);
        if let Some(home) = &hop.home {
            command.arg("--home").arg(home);
        }
        command.arg("api").stdin(Stdio::piped()).stdout(Stdio::piped()).stderr(Stdio::piped());
        // Ctrl-C in a terminal is for this program. hop leaves when its input closes.
        #[cfg(unix)]
        std::os::unix::process::CommandExt::process_group(&mut command, 0);
        let mut child = {
            // macOS can't make a pipe that is private from the start, so a hop
            // started at the same moment could hold this one open.
            static ONE_BY_ONE: Mutex<()> = Mutex::new(());
            let _guard = lock(&ONE_BY_ONE);
            command.spawn().map_err(|error| {
                let program = hop.program.display();
                Error::new(ErrorCode::HopFailed, format!("can't start {program}: {error}. To install it: https://github.com/TheAlphaOnes/hop#install"))
            })?
        };
        let (stdin, stdout, stderr) =
            (child.stdin.take(), child.stdout.take(), child.stderr.take());
        let news = Arc::new(News::default());
        let process = Self {
            stdin: Arc::new(Mutex::new(stdin)),
            child: Mutex::new(Some(child)),
            news: news.clone(),
        };
        let (Some(stdout), Some(stderr)) = (stdout, stderr) else {
            return Err(Error::new(ErrorCode::HopFailed, "hop has no output"));
        };
        listen(stderr, news.clone());
        let frames = Frames { stdout: BufReader::new(stdout), ahead: VecDeque::new(), news };
        // When this fails, hop says why, or its error output does.
        let _ = process.send(&format!("{request}\n"));
        Ok((process, frames))
    }

    /// Waits while the pipe to hop is full.
    pub fn send(&self, line: &str) -> io::Result<()> {
        match lock(&self.stdin).as_mut() {
            Some(stdin) => stdin.write_all(line.as_bytes()),
            None => Err(io::ErrorKind::BrokenPipe.into()),
        }
    }

    /// Closes the pipe and waits for hop, on a thread that ends soon.
    pub fn leave(&self) {
        let Some(mut child) = lock(&self.child).take() else {
            return;
        };
        let stdin = self.stdin.clone();
        thread::spawn(move || {
            let deadline = Instant::now() + GRACE;
            loop {
                // Whoever waits in `send` has the lock. Then only the end of
                // hop ends that.
                if let Ok(mut stdin) = stdin.try_lock() {
                    stdin.take();
                }
                if matches!(child.try_wait(), Ok(Some(_))) {
                    return;
                }
                if Instant::now() >= deadline {
                    let _ = child.kill();
                    let _ = child.wait();
                    return;
                }
                thread::sleep(Duration::from_millis(10));
            }
        });
    }
}

impl Drop for Process {
    fn drop(&mut self) {
        self.leave();
    }
}

impl News {
    pub fn state(&self) -> MutexGuard<'_, State> {
        lock(&self.state)
    }
}

impl Frames {
    /// The next line. An error of the machine, and a hop that breaks, is an `Err`.
    pub fn next(&mut self) -> Result<Frame, Error> {
        self.ahead.pop_front().unwrap_or_else(|| self.read())
    }

    /// Finds the end without taking anything away from `next`. Only for a hop
    /// that is gone: then no more is left than a pipe can hold.
    pub fn find_end(&mut self) -> Result<End, Error> {
        loop {
            let frame = self.read();
            let end = match &frame {
                Ok(frame) => frame.end.clone().map(Ok),
                Err(error) => Some(Err(error.clone())),
            };
            self.ahead.push_back(frame);
            if let Some(end) = end {
                return end;
            }
        }
    }

    fn read(&mut self) -> Result<Frame, Error> {
        let mut line = Vec::new();
        let limit = LONGEST_LINE as u64 + 1;
        let read = (&mut self.stdout).take(limit).read_until(b'\n', &mut line);
        if line.len() > LONGEST_LINE {
            return Err(Error::new(ErrorCode::HopFailed, "hop sent a line that is too long"));
        }
        if read.is_err() || !line.ends_with(b"\n") {
            let (news, patience) = (&self.news, Duration::from_millis(500));
            let silent = |state: &mut State| state.complaint.is_none();
            let state = news.changed.wait_timeout_while(news.state(), patience, silent);
            let state = state.unwrap_or_else(PoisonError::into_inner).0;
            let message = match state.complaint.as_deref() {
                None | Some("") => "hop ended too early".to_owned(),
                Some(complaint) => format!("hop ended too early: {complaint}"),
            };
            return Err(Error::new(ErrorCode::HopFailed, message));
        }
        let mut frame: Frame = serde_json::from_slice(&line).map_err(|error| {
            Error::new(ErrorCode::HopFailed, format!("hop sent a broken line: {error}"))
        })?;
        // An error with a machine ends the news of that machine, not hop.
        match frame.error.take() {
            Some(error) if frame.machine.is_none() => Err(error),
            error => {
                frame.error = error;
                Ok(frame)
            }
        }
    }
}

/// Reads what hop complains about, so that hop never waits for that, and keeps
/// the end of it. It also tells everybody when hop is gone.
fn listen(mut stderr: impl Read + Send + 'static, news: Arc<News>) {
    thread::spawn(move || {
        let (mut end, mut buffer) = (Vec::new(), [0; 1024]);
        loop {
            match stderr.read(&mut buffer) {
                Err(error) if error.kind() == io::ErrorKind::Interrupted => {}
                Ok(0) | Err(_) => break,
                Ok(n) => {
                    end.extend_from_slice(&buffer[..n]);
                    end.drain(..end.len().saturating_sub(LONGEST_COMPLAINT));
                }
            }
        }
        news.state().complaint = Some(String::from_utf8_lossy(&end).trim().to_owned());
        news.changed.notify_all();
    });
}
