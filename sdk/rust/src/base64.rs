//! The usual base64 with padding. Strict, because a wrong letter means that
//! bytes of a program are damaged.

const LETTERS: &[u8; 64] = b"ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";

/// Bytes in a JSON line.
#[derive(serde::Deserialize)]
#[serde(try_from = "String")]
pub struct Bytes(pub Vec<u8>);

impl TryFrom<String> for Bytes {
    type Error = &'static str;

    fn try_from(text: String) -> Result<Self, Self::Error> {
        decode(text.as_bytes()).map(Self).ok_or("bad base64")
    }
}

pub fn encode(data: &[u8]) -> String {
    let mut text = String::with_capacity(data.len().div_ceil(3) * 4);
    for group in data.chunks(3) {
        let byte = |i: usize| u32::from(group.get(i).copied().unwrap_or(0));
        let bits = byte(0) << 16 | byte(1) << 8 | byte(2);
        for i in 0..4 {
            let letter = LETTERS[(bits >> (18 - 6 * i)) as usize & 63];
            text.push(if i <= group.len() { letter as char } else { '=' });
        }
    }
    text
}

pub fn decode(text: &[u8]) -> Option<Vec<u8>> {
    let padding = text.iter().rev().take_while(|letter| **letter == b'=').count();
    if !text.len().is_multiple_of(4) || padding > 2 {
        return None;
    }
    let mut data = Vec::with_capacity(text.len() / 4 * 3);
    for group in text[..text.len() - padding].chunks(4) {
        let mut bits = 0;
        for letter in group {
            bits = bits << 6 | value(*letter)?;
        }
        // The last letter can have bits that belong to no byte. They must be 0.
        let (bytes, extra) = (group.len() * 6 / 8, group.len() * 6 % 8);
        if bits & ((1 << extra) - 1) != 0 {
            return None;
        }
        data.extend_from_slice(&(bits >> extra).to_be_bytes()[4 - bytes..]);
    }
    Some(data)
}

fn value(letter: u8) -> Option<u32> {
    let value = match letter {
        b'A'..=b'Z' => letter - b'A',
        b'a'..=b'z' => letter - b'a' + 26,
        b'0'..=b'9' => letter - b'0' + 52,
        b'+' => 62,
        b'/' => 63,
        _ => return None,
    };
    Some(value.into())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn known_vectors() {
        // From RFC 4648, and one with the last two letters of the alphabet.
        let known: [(&[u8], &str); 8] = [
            (b"", ""),
            (b"f", "Zg=="),
            (b"fo", "Zm8="),
            (b"foo", "Zm9v"),
            (b"foob", "Zm9vYg=="),
            (b"fooba", "Zm9vYmE="),
            (b"foobar", "Zm9vYmFy"),
            (&[0xfb, 0xff, 0xbf], "+/+/"),
        ];
        for (data, text) in known {
            assert_eq!(encode(data), text);
            assert_eq!(decode(text.as_bytes()).as_deref(), Some(data));
        }
    }

    #[test]
    fn round_trips() {
        let all: Vec<u8> = (0..=255).cycle().take(1000).collect();
        for length in 0..all.len() {
            let data = &all[length / 3..length];
            assert_eq!(decode(encode(data).as_bytes()).as_deref(), Some(data));
        }
    }

    #[test]
    fn bad_input_is_refused() {
        for text in [
            "Z", "Zg", "Zg=", "Zm9vYg", "=", "==", "====", "Z===", "Zg==Zg==", "Z=g=", "Zm9v\n",
            "Zm 9", "Zm9-", "Zm9_", "Zm9é", "Zh==", "Zm9=",
        ] {
            assert_eq!(decode(text.as_bytes()), None, "{text:?}");
        }
    }
}
