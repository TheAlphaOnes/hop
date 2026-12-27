/// Makes an enum of words of the protocol. A word that this version does not
/// know stays as it is.
macro_rules! words {
    ($(#[$about:meta])* $name:ident { $($(#[$doc:meta])* $variant:ident = $word:literal,)+ }) => {
        $(#[$about])*
        #[derive(Clone, Debug, PartialEq, Eq, Hash, serde::Deserialize)]
        #[serde(from = "String")]
        #[non_exhaustive]
        pub enum $name {
            $($(#[$doc])* $variant,)+
            /// A word that this version of the crate does not know.
            Other(String),
        }

        impl $name {
            /// The word in the protocol.
            pub fn as_str(&self) -> &str {
                match self {
                    $(Self::$variant => $word,)+
                    Self::Other(word) => word,
                }
            }
        }

        impl From<String> for $name {
            fn from(word: String) -> Self {
                match word.as_str() {
                    $($word => Self::$variant,)+
                    _ => Self::Other(word),
                }
            }
        }

        impl Default for $name {
            fn default() -> Self {
                Self::Other(String::new())
            }
        }

        impl std::fmt::Display for $name {
            fn fmt(&self, f: &mut std::fmt::Formatter) -> std::fmt::Result {
                f.write_str(self.as_str())
            }
        }
    };
}
pub(crate) use words;

words! {
    /// Why something did not work. The codes are for programs and never change
    /// their meaning.
    ErrorCode {
        /// The request was not understood.
        BadRequest = "bad_request",
        /// The machine speaks another version of the protocol.
        Version = "version",
        /// Not paired, or the owner took the access away.
        NoAccess = "no_access",
        /// The rights don't allow it.
        Forbidden = "forbidden",
        /// The owner must allow it, see [`Error::approval`]. Then send the same again.
        ApprovalRequired = "approval_required",
        /// No such session, machine or file.
        NotFound = "not_found",
        /// Too many sessions, or too large.
        Limit = "limit",
        /// The machine can't do it, for example because it has no sandbox.
        Unavailable = "unavailable",
        /// A bug, or a broken machine.
        Internal = "internal",
        /// Another client attached to the session.
        TakenOver = "taken_over",
        /// No connection.
        Unreachable = "unreachable",
        /// Another machine answers. Somebody may be in between.
        WrongHostKey = "wrong_host_key",
        /// The `hop` program on this computer is missing or broke.
        HopFailed = "hop_failed",
        /// This program left the session with [`Session::detach`](crate::Session::detach).
        Detached = "detached",
    }
}

/// The one error of this crate.
#[derive(Clone, Debug, PartialEq, Eq, serde::Deserialize)]
pub struct Error {
    code: ErrorCode,
    #[serde(default)]
    message: String,
    approval: Option<String>,
}

impl Error {
    pub(crate) fn new(code: ErrorCode, message: impl Into<String>) -> Self {
        Self { code, message: message.into(), approval: None }
    }

    /// For programs.
    pub fn code(&self) -> &ErrorCode {
        &self.code
    }

    /// For people.
    pub fn message(&self) -> &str {
        &self.message
    }

    /// The id for `hop approve`, with [`ErrorCode::ApprovalRequired`].
    pub fn approval(&self) -> Option<&str> {
        self.approval.as_deref()
    }
}

impl std::fmt::Display for Error {
    fn fmt(&self, f: &mut std::fmt::Formatter) -> std::fmt::Result {
        write!(f, "{} ({})", self.message, self.code)
    }
}

impl std::error::Error for Error {}
