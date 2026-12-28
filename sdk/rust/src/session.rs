use std::{
    collections::VecDeque,
    io::{self, Write},
    mem,
    sync::{Arc, Mutex, MutexGuard, PoisonError},
    thread,
    time::{Duration, Instant},
};

use crate::{
    Error, ErrorCode, Machine, base64,
    error::words,
    process::{Frame, Frames, Process, State, lock},
};

/// How much input goes into one line. A signal can go between two lines.
const PIECE: usize = 64 << 10;

/// Something that a session tells, in the order in which it happened.
#[derive(Clone, Debug, PartialEq, Eq)]
pub enum Event<T = Vec<u8>> {
    /// Standard output of the program.
    Stdout(T),
    /// Standard error of the program.
    Stderr(T),
    /// The connection changed. Output is never lost by that, only late.
    Link(Link),
}

/// A change of the connection to the machine.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Link {
    /// The connection is lost. hop tries to make a new one.
    Lost,
    /// The connection is there again.
    Back,
}

/// What [`Session::signal`] can send.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Signal {
    /// Like Ctrl-C.
    Interrupt,
    /// Asks the program to end.
    Terminate,
}

words! {
    /// Why a session ended.
    EndReason {
        /// The program ended by itself. See the exit code.
        Exit = "exit",
        /// A signal from elsewhere. The code is 128 + signal.
        Signal = "signal",
        /// A client or the owner stopped it, or nobody was connected any more.
        Stopped = "stopped",
        /// It took too long.
        Timeout = "timeout",
        /// It wrote too much.
        OutputLimit = "output_limit",
        /// It took more memory or processes than the owner allows.
        ResourceLimit = "resource_limit",
        /// It never started.
        Failed = "failed",
        /// The machine restarted, or hop was killed there.
        Lost = "lost",
    }
}

/// How a session ended.
#[derive(Clone, Debug, PartialEq, Eq, serde::Deserialize)]
#[non_exhaustive]
pub struct End {
    /// Look here first. The code has a meaning only for some reasons.
    pub reason: EndReason,
    /// The exit code, or 128 + signal, or -1.
    #[serde(default = "no_code")]
    pub code: i32,
    /// For people. Often empty.
    #[serde(default)]
    pub message: String,
}

fn no_code() -> i32 {
    -1
}

impl End {
    /// The program ended by itself, with exit code 0.
    pub fn success(&self) -> bool {
        self.reason == EndReason::Exit && self.code == 0
    }
}

struct Shared {
    process: Process,
    /// Locked while somebody reads.
    frames: Mutex<Frames>,
}

impl Shared {
    fn state(&self) -> MutexGuard<'_, State> {
        self.process.news.state()
    }

    /// Only the first end counts.
    fn end(&self, end: Result<End, Error>) {
        self.state().end.get_or_insert(end);
        self.process.news.changed.notify_all();
        self.process.leave();
    }

    /// The next line. An end is noted before anybody else can read on, who would
    /// find nothing there and take that for a hop that broke.
    fn next(&self) -> Result<Frame, Error> {
        let mut frames = lock(&self.frames);
        let next = frames.next();
        match &next {
            Ok(Frame { end: Some(end), .. }) => self.end(Ok(end.clone())),
            Ok(_) => {}
            Err(error) => self.end(Err(error.clone())),
        }
        next
    }

    /// Finds the end when hop is gone, unless somebody else read it already.
    fn find_end(&self) {
        let mut frames = lock(&self.frames);
        let known = self.state().end.is_some();
        if !known {
            self.end(frames.find_end());
        }
    }
}

/// A program on a machine that looks like a child process, also when the
/// connection is lost and made again.
///
/// All methods take `&self`, so threads can share it in an [`Arc`]. Dropping it
/// is the same as [`Session::detach`].
pub struct Session {
    id: String,
    machine: Machine,
    shared: Arc<Shared>,
}

impl Session {
    pub(crate) fn new(
        id: String,
        machine: Machine,
        process: Process,
        frames: Frames,
        position: u64,
        has_stdin: bool,
    ) -> Self {
        let mut state = process.news.state();
        (state.position, state.stdin_taken) = (position, !has_stdin);
        drop(state);
        Self { id, machine, shared: Arc::new(Shared { process, frames: Mutex::new(frames) }) }
    }

    /// Save it together with [`Session::position`] to go on later.
    pub fn id(&self) -> &str {
        &self.id
    }

    /// The machine that runs it, also when a selector such as `@linux` chose it.
    pub fn machine(&self) -> &str {
        self.machine.name()
    }

    /// The place after the last output that [`Output`] or [`Lines`] gave to
    /// this program. For [`Machine::attach`].
    pub fn position(&self) -> u64 {
        self.shared.state().position
    }

    /// Whether there was a connection when the output was last read.
    pub fn connected(&self) -> bool {
        !self.shared.state().link_lost
    }

    /// The input. `None` when it was taken, or when the program has none.
    pub fn take_stdin(&self) -> Option<Stdin> {
        let taken = mem::replace(&mut self.shared.state().stdin_taken, true);
        (!taken).then(|| Stdin { shared: self.shared.clone() })
    }

    /// The output. `None` when it was taken, or thrown away by [`Session::wait`].
    pub fn take_output(&self) -> Option<Output> {
        let mut state = self.shared.state();
        if mem::replace(&mut state.output_taken, true) || state.output_held {
            return None;
        }
        state.output_held = true;
        Some(Output { shared: self.shared.clone(), over: false })
    }

    /// Sends a signal. It comes after the input that was written before, so it
    /// waits when the program does not read that; [`Session::stop`] does not.
    /// It is no error when the program has ended.
    pub fn signal(&self, signal: Signal) -> Result<(), Error> {
        let line = match signal {
            Signal::Interrupt => "{\"signal\":\"interrupt\"}\n",
            Signal::Terminate => "{\"signal\":\"terminate\"}\n",
        };
        match (self.shared.process.send(line), &self.shared.state().end) {
            (Err(_), Some(Err(error))) => Err(error.clone()),
            _ => Ok(()),
        }
    }

    /// Waits for the end. An `Err` means that this program lost sight of the
    /// session, which can still run.
    ///
    /// The end comes after all output. So whoever has the [`Output`] should read
    /// it or drop it: when much of it is left, this waits for that. Output that
    /// nobody has is thrown away from now on.
    pub fn wait(&self) -> Result<End, Error> {
        loop {
            if let Some(end) = self.wait_timeout(Duration::MAX) {
                return end;
            }
        }
    }

    /// Like [`Session::wait`], but gives `None` after this time.
    pub fn wait_timeout(&self, time: Duration) -> Option<Result<End, Error>> {
        let deadline = Instant::now().checked_add(time);
        let mut state = self.shared.state();
        loop {
            if state.end.is_some() {
                return state.end.clone();
            }
            if !state.output_held {
                state.output_held = true;
                let mut rest = Output { shared: self.shared.clone(), over: false };
                thread::spawn(move || while rest.read().is_some() {});
            } else if state.complaint.is_some() {
                // hop is gone, but whoever has the output may not be reading it.
                drop(state);
                self.shared.find_end();
                state = self.shared.state();
                continue;
            }
            let left = deadline.map_or(Duration::from_secs(3600), |deadline| {
                deadline.saturating_duration_since(Instant::now())
            });
            if left.is_zero() {
                return None;
            }
            let changed = self.shared.process.news.changed.wait_timeout(state, left);
            state = changed.unwrap_or_else(PoisonError::into_inner).0;
        }
    }

    /// Ends the program and what it started, and answers when it is over. It
    /// uses a connection of its own, so it also works when input waits.
    pub fn stop(&self) -> Result<(), Error> {
        self.machine.stop(&self.id)
    }

    /// Leaves. The program goes on for its `keep`, and [`Machine::attach`] finds
    /// it again. Does not wait. All others who use this session get their end.
    ///
    /// Dropping a [`Stdin`] closes the input of the program. If that should stay
    /// open, detach first.
    pub fn detach(&self) {
        let left = Error::new(ErrorCode::Detached, "this program left the session");
        self.shared.end(Err(left));
    }
}

impl Drop for Session {
    fn drop(&mut self) {
        self.detach();
    }
}

/// The input of a session. Dropping it closes the input.
///
/// Like the input of a child process it has no buffer, and it waits when the
/// program does not read. So write whole messages, or put it in a
/// [`BufWriter`](io::BufWriter).
pub struct Stdin {
    shared: Arc<Shared>,
}

impl Write for Stdin {
    fn write(&mut self, data: &[u8]) -> io::Result<usize> {
        let piece = &data[..data.len().min(PIECE)];
        if !piece.is_empty() {
            let line = format!("{{\"in\":\"{}\"}}\n", base64::encode(piece));
            self.shared.process.send(&line)?;
        }
        Ok(piece.len())
    }

    fn flush(&mut self) -> io::Result<()> {
        Ok(())
    }
}

impl Drop for Stdin {
    fn drop(&mut self) {
        // Fails when the session is over, and then nobody needs it.
        let _ = self.shared.process.send("{\"eof\":true}\n");
    }
}

/// All that a session tells, as one iterator in the right order.
///
/// It reads only when asked. While nobody asks, hop waits and the output stays
/// on the machine. It ends when the session is over, or hop broke, or somebody
/// detached: [`Session::wait`] knows which.
pub struct Output {
    shared: Arc<Shared>,
    over: bool,
}

impl Output {
    /// The same, cut into lines of text.
    pub fn lines(self) -> Lines {
        let read = self.position();
        Lines { output: self, stdout: Vec::new(), stderr: Vec::new(), ready: VecDeque::new(), read }
    }

    /// The same as [`Session::position`], for a thread that has only this.
    pub fn position(&self) -> u64 {
        self.shared.state().position
    }

    /// The next event, and the position after it if it is output.
    fn read(&mut self) -> Option<(Event, Option<u64>)> {
        if self.over {
            return None;
        }
        while let Ok(frame) = self.shared.next() {
            if let Some(data) = frame.out {
                return Some((Event::Stdout(data.0), frame.pos));
            }
            if let Some(data) = frame.err {
                return Some((Event::Stderr(data.0), frame.pos));
            }
            if frame.end.is_some() {
                break;
            }
            let link = match frame.link.as_deref() {
                Some("lost") => Link::Lost,
                Some("back") => Link::Back,
                _ => continue,
            };
            self.shared.state().link_lost = link == Link::Lost;
            return Some((Event::Link(link), None));
        }
        self.over = true;
        None
    }

    /// Notes what this program got.
    fn gave(&self, position: Option<u64>) {
        if let Some(position) = position {
            self.shared.state().position = position;
        }
    }
}

impl Iterator for Output {
    type Item = Event;

    fn next(&mut self) -> Option<Event> {
        let (event, position) = self.read()?;
        self.gave(position);
        Some(event)
    }
}

impl Drop for Output {
    fn drop(&mut self) {
        // Whoever waits for the end reads the rest.
        self.shared.state().output_held = false;
        self.shared.process.news.changed.notify_all();
    }
}

/// The lines of an [`Output`], without their ends. Bytes that are not UTF-8
/// become `U+FFFD`.
///
/// The position moves only to places where no line is cut. So a program that
/// goes on from there gets each line whole. It can get the last few again, if it
/// stopped while a line was still arriving.
pub struct Lines {
    output: Output,
    stdout: Vec<u8>,
    stderr: Vec<u8>,
    ready: VecDeque<Event<String>>,
    /// The place after all that is in the fields above.
    read: u64,
}

impl Lines {
    /// The same as [`Session::position`], for a thread that has only this.
    pub fn position(&self) -> u64 {
        self.output.position()
    }

    /// Adds output, and moves what are whole lines now to `ready`.
    fn cut(&mut self, is_error: bool, data: &[u8]) {
        let rest = if is_error { &mut self.stderr } else { &mut self.stdout };
        for piece in data.split_inclusive(|byte| *byte == b'\n') {
            rest.extend_from_slice(piece);
            if let Some(line) = rest.strip_suffix(b"\n") {
                let line = String::from_utf8_lossy(line.strip_suffix(b"\r").unwrap_or(line));
                let event = if is_error { Event::Stderr } else { Event::Stdout };
                self.ready.push_back(event(line.into_owned()));
                rest.clear();
            }
        }
    }
}

impl Iterator for Lines {
    type Item = Event<String>;

    fn next(&mut self) -> Option<Event<String>> {
        while self.ready.is_empty() {
            let Some((event, position)) = self.output.read() else {
                // The last line of a program may have no end. But when only this
                // side left, the rest of the line is still to come.
                if matches!(self.output.shared.state().end, Some(Ok(_))) {
                    if !self.stdout.is_empty() {
                        self.cut(false, b"\n");
                    }
                    if !self.stderr.is_empty() {
                        self.cut(true, b"\n");
                    }
                }
                break;
            };
            self.read = position.unwrap_or(self.read);
            match event {
                Event::Stdout(data) => self.cut(false, &data),
                Event::Stderr(data) => self.cut(true, &data),
                Event::Link(link) => return Some(Event::Link(link)),
            }
        }
        let line = self.ready.pop_front()?;
        if self.ready.is_empty() && self.stdout.is_empty() && self.stderr.is_empty() {
            self.output.gave(Some(self.read));
        }
        Some(line)
    }
}
