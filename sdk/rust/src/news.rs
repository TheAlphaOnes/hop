//! What [`Hop::watch`] tells.

use serde::Deserialize;
use serde_json::json;

use crate::{
    Error, ErrorCode, Hop, Link, SessionInfo,
    process::{Frame, Frames, Process},
};

/// A command that waits for the owner of a machine, who runs `hop approve <id>`
/// there.
#[derive(Clone, Debug, Default, Deserialize)]
#[serde(default)]
#[non_exhaustive]
pub struct Approval {
    /// For `hop approve`.
    pub id: String,
    /// The arguments, with the program first.
    pub command: Vec<String>,
    /// When it no longer waits, as in RFC 3339.
    pub expires: String,
}

/// What a machine has too little of.
#[derive(Clone, Debug, Default, Deserialize)]
#[serde(default)]
#[non_exhaustive]
pub struct Overload {
    /// `memory` or `processor`.
    pub why: String,
    /// Bytes.
    pub memory: u64,
    /// Bytes that are left of it.
    pub free: u64,
    /// The load of the last minute for each core.
    pub busy: f64,
}

/// One thing that a watch tells about a machine.
#[derive(Clone, Debug)]
#[non_exhaustive]
pub enum News {
    /// Comes first, and again after a lost connection.
    State {
        /// Its name on this computer.
        machine: String,
        /// Those that live.
        sessions: Vec<SessionInfo>,
        /// What waits for the owner.
        approvals: Vec<Approval>,
        /// Set if the machine has too much to do.
        overload: Option<Overload>,
    },
    /// The machine has too much to do.
    Overloaded {
        /// Its name on this computer.
        machine: String,
        /// What it has too little of.
        overload: Overload,
        /// The session of this computer that takes the most, if it has one.
        session: Option<SessionInfo>,
    },
    /// It is no longer overloaded.
    Relieved {
        /// Its name on this computer.
        machine: String,
    },
    /// A session began.
    Started {
        /// Its name on this computer.
        machine: String,
        /// The session.
        session: SessionInfo,
    },
    /// A session is over.
    Ended {
        /// Its name on this computer.
        machine: String,
        /// The session, with how it ended.
        session: SessionInfo,
    },
    /// A command waits for the owner.
    Approval {
        /// Its name on this computer.
        machine: String,
        /// The command.
        approval: Approval,
    },
    /// It no longer waits: yes, no, or too late.
    Answered {
        /// Its name on this computer.
        machine: String,
        /// The command.
        approval: Approval,
    },
    /// The connection changed.
    Link {
        /// Its name on this computer.
        machine: String,
        /// Lost or back.
        link: Link,
    },
    /// Waiting does not help, and nothing more comes from this machine.
    Error {
        /// Its name on this computer.
        machine: String,
        /// Why.
        error: Error,
    },
}

/// The news of one or more machines, one at a time. It goes on until it is
/// dropped, which ends hop, or until hop can't go on: then the last item is an
/// error. [`Iterator::next`] waits for news.
pub struct Watch {
    // Dropping it ends hop.
    _process: Process,
    frames: Frames,
    over: bool,
}

/// The event in a line.
#[derive(Deserialize)]
struct Event {
    r#type: String,
    #[serde(default)]
    sessions: Vec<SessionInfo>,
    #[serde(default)]
    approvals: Vec<Approval>,
    session: Option<SessionInfo>,
    approval: Option<Approval>,
    overload: Option<Overload>,
}

impl Hop {
    /// What starts, ends and waits for a yes on these machines, or on all of
    /// them when none is named, also those that are added later. hop comes back
    /// after a lost connection by itself.
    pub fn watch(&self, machines: &[&str]) -> Result<Watch, Error> {
        let (process, frames) = Process::start(self, "watch", json!({"machines": machines}))?;
        Ok(Watch { _process: process, frames, over: false })
    }
}

/// What this version does not know gives `None`.
fn news(mut frame: Frame) -> Result<Option<News>, Error> {
    let Some(machine) = frame.machine.take() else {
        return Ok(None);
    };
    if let Some(error) = frame.error {
        return Ok(Some(News::Error { machine, error }));
    }
    let link = match frame.link.as_deref() {
        Some("lost") => Some(Link::Lost),
        Some("back") => Some(Link::Back),
        _ => None,
    };
    if let Some(link) = link {
        return Ok(Some(News::Link { machine, link }));
    }
    let Some(event) = frame.event else {
        return Ok(None);
    };
    let event: Event = serde_json::from_value(event).map_err(broken)?;
    Ok(match (event.r#type.as_str(), event.session, event.approval) {
        ("state", ..) => {
            let Event { sessions, approvals, overload, .. } = event;
            Some(News::State { machine, sessions, approvals, overload })
        }
        ("overloaded", session, _) => {
            event.overload.map(|overload| News::Overloaded { machine, overload, session })
        }
        ("relieved", ..) => Some(News::Relieved { machine }),
        ("started", Some(session), _) => Some(News::Started { machine, session }),
        ("ended", Some(session), _) => Some(News::Ended { machine, session }),
        ("approval", _, Some(approval)) => Some(News::Approval { machine, approval }),
        ("answered", _, Some(approval)) => Some(News::Answered { machine, approval }),
        _ => None,
    })
}

fn broken(error: serde_json::Error) -> Error {
    Error::new(ErrorCode::HopFailed, format!("hop sent broken news: {error}"))
}

impl Iterator for Watch {
    type Item = Result<News, Error>;

    fn next(&mut self) -> Option<Self::Item> {
        while !self.over {
            let item = match self.frames.next() {
                Ok(Frame { ok: Some(_), .. }) => break,
                Ok(frame) => news(frame).transpose(),
                Err(error) => Some(Err(error)),
            };
            if let Some(item) = item {
                self.over = item.is_err();
                return Some(item);
            }
        }
        self.over = true;
        None
    }
}
