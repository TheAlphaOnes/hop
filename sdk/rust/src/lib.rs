#![doc = include_str!("../README.md")]
#![forbid(unsafe_code)]
#![warn(missing_docs)]

mod base64;
mod error;
mod machine;
mod news;
mod process;
mod session;

pub use error::{Error, ErrorCode};
pub use machine::{
    Agent, Command, File, FileKind, Files, Finished, Hop, Info, Input, Limits, Logs, Machine,
    MachineEntry, Options, SessionInfo, SessionState, Version,
};
pub use news::{Approval, News, Watch};
pub use session::{End, EndReason, Event, Lines, Link, Output, Session, Signal, Stdin};
