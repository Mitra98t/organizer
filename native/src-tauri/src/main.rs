// The desktop entry point; the app itself is in lib.rs, shared with Android and iOS.
#![cfg_attr(not(debug_assertions), windows_subsystem = "windows")]

fn main() {
    organizer_app_lib::run();
}
