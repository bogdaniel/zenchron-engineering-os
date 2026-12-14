//! `chronwarden`: the local CLI. It implements `subject check`, `review decide` and `version`; any other command fails.

use std::io::{self, Read, Write};
use std::process::ExitCode;

use chronwarden_api::{
    MAX_REQUEST_BYTES, Outcome, Response, check_subject, decide_review, version,
};

const EXIT_REJECTED: u8 = 1;
const EXIT_ERROR: u8 = 2;

fn main() -> ExitCode {
    let args: Vec<String> = std::env::args().skip(1).collect();
    let command: fn(&[u8]) -> Response = match args.iter().map(String::as_str).collect::<Vec<_>>()[..]
    {
        ["subject", "check"] => check_subject,
        ["review", "decide"] => decide_review,
        ["version"] => return write_stdout(&version()),
        _ => {
            eprintln!(
                "usage: chronwarden (subject check | review decide) < request | chronwarden version"
            );
            return ExitCode::from(EXIT_ERROR);
        }
    };
    let mut input = Vec::new();
    // Read one byte past the limit so an oversized request is detected without buffering all of it.
    if let Err(error) = io::stdin()
        .take(MAX_REQUEST_BYTES as u64 + 1)
        .read_to_end(&mut input)
    {
        eprintln!("chronwarden: reading stdin: {error}");
        return ExitCode::from(EXIT_ERROR);
    }
    let response = command(&input);
    let written = write_stdout(&response.to_string());
    if written != ExitCode::SUCCESS {
        return written;
    }
    match response.outcome {
        Outcome::Accepted { .. } => ExitCode::SUCCESS,
        Outcome::Rejected(_) => ExitCode::from(EXIT_REJECTED),
        Outcome::Error(_) => ExitCode::from(EXIT_ERROR),
    }
}

fn write_stdout(text: &str) -> ExitCode {
    if let Err(error) = io::stdout().lock().write_all(text.as_bytes()) {
        eprintln!("chronwarden: writing stdout: {error}");
        return ExitCode::from(EXIT_ERROR);
    }
    ExitCode::SUCCESS
}
