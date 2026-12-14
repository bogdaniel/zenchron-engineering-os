//! `chronwarden`: the local CLI. It implements only `subject check` so far; any other command fails.

use std::io::{self, Read, Write};
use std::process::ExitCode;

use chronwarden_api::{MAX_REQUEST_BYTES, Outcome, check_subject};

const EXIT_REJECTED: u8 = 1;
const EXIT_ERROR: u8 = 2;

fn main() -> ExitCode {
    let args: Vec<String> = std::env::args().skip(1).collect();
    if args != ["subject", "check"] {
        eprintln!("usage: chronwarden subject check < request");
        return ExitCode::from(EXIT_ERROR);
    }
    let mut input = Vec::new();
    // Read one byte past the limit so an oversized request is detected without buffering all of it.
    if let Err(error) = io::stdin()
        .take(MAX_REQUEST_BYTES as u64 + 1)
        .read_to_end(&mut input)
    {
        eprintln!("chronwarden: reading stdin: {error}");
        return ExitCode::from(EXIT_ERROR);
    }
    let response = check_subject(&input);
    if let Err(error) = io::stdout()
        .lock()
        .write_all(response.to_string().as_bytes())
    {
        eprintln!("chronwarden: writing stdout: {error}");
        return ExitCode::from(EXIT_ERROR);
    }
    match response.outcome {
        Outcome::Accepted { .. } => ExitCode::SUCCESS,
        Outcome::Rejected(_) => ExitCode::from(EXIT_REJECTED),
        Outcome::Error(_) => ExitCode::from(EXIT_ERROR),
    }
}
