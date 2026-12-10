// XKB keysym and Linux evdev mouse button mapping for xdg-desktop-portal RemoteDesktop.

pub const BTN_LEFT: i32 = 0x110;
pub const BTN_RIGHT: i32 = 0x111;
pub const BTN_MIDDLE: i32 = 0x112;

pub fn mouse_button_code(name: &str) -> Result<i32, String> {
    match name.to_ascii_lowercase().as_str() {
        "left" | "1" => Ok(BTN_LEFT),
        "right" | "3" => Ok(BTN_RIGHT),
        "middle" | "2" => Ok(BTN_MIDDLE),
        other => Err(format!("unknown mouse button: {other}")),
    }
}

pub fn key_name_to_keysym(name: &str) -> Result<i32, String> {
    let trimmed = name.trim();
    let lower = trimmed.to_ascii_lowercase();
    let sym: u32 = match lower.as_str() {
        "return" | "enter" => 0xff0d,
        "escape" | "esc" => 0xff1b,
        "tab" => 0xff09,
        "backspace" | "bksp" => 0xff08,
        "delete" | "del" => 0xffff,
        "insert" | "ins" => 0xff63,
        "space" => 0x0020,
        "home" => 0xff50,
        "end" => 0xff57,
        "pageup" | "page_up" | "pgup" => 0xff55,
        "pagedown" | "page_down" | "pgdn" => 0xff56,
        "left" | "arrowleft" => 0xff51,
        "up" | "arrowup" => 0xff52,
        "right" | "arrowright" => 0xff53,
        "down" | "arrowdown" => 0xff54,
        "ctrl" | "control" | "ctrl_l" | "control_l" => 0xffe3,
        "ctrl_r" | "control_r" => 0xffe4,
        "shift" | "shift_l" => 0xffe1,
        "shift_r" => 0xffe2,
        "alt" | "alt_l" => 0xffe9,
        "alt_r" => 0xffea,
        "super" | "meta" | "win" | "cmd" | "super_l" => 0xffeb,
        "super_r" => 0xffec,
        "f1" => 0xffbe,
        "f2" => 0xffbf,
        "f3" => 0xffc0,
        "f4" => 0xffc1,
        "f5" => 0xffc2,
        "f6" => 0xffc3,
        "f7" => 0xffc4,
        "f8" => 0xffc5,
        "f9" => 0xffc6,
        "f10" => 0xffc7,
        "f11" => 0xffc8,
        "f12" => 0xffc9,
        _ => {
            let mut chars = trimmed.chars();
            if let (Some(ch), None) = (chars.next(), chars.next()) {
                char_to_keysym(ch)
            } else {
                return Err(format!("unknown key name: {name}"));
            }
        }
    };
    Ok(sym as i32)
}

pub fn char_to_keysym(ch: char) -> u32 {
    match ch {
        '\n' | '\r' => 0xff0d,
        '\t' => 0xff09,
        c if (0x20..=0x7e).contains(&(c as u32)) => c as u32,
        c if (0xa0..=0xff).contains(&(c as u32)) => c as u32,
        c => 0x0100_0000 | (c as u32),
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn maps_common_keys_and_unicode() {
        assert_eq!(key_name_to_keysym("Return").unwrap(), 0xff0d);
        assert_eq!(key_name_to_keysym("Ctrl").unwrap(), 0xffe3);
        assert_eq!(key_name_to_keysym("a").unwrap(), 'a' as i32);
        assert_eq!(char_to_keysym('한'), 0x0100_0000 | ('한' as u32));
        assert_eq!(mouse_button_code("left").unwrap(), BTN_LEFT);
    }
}
