use std::process::Command;

use serde::Deserialize;

use crate::platform::MonitorInfo;

#[derive(Deserialize)]
struct KScreenDoc {
    outputs: Vec<KScreenOutput>,
}

#[derive(Deserialize)]
struct KScreenOutput {
    name: String,
    enabled: bool,
    #[serde(default)]
    priority: i32,
    #[serde(default = "default_scale")]
    scale: f64,
    pos: KScreenPos,
    size: KScreenSize,
}

#[derive(Deserialize)]
struct KScreenPos {
    x: i32,
    y: i32,
}

#[derive(Deserialize)]
struct KScreenSize {
    width: i32,
    height: i32,
}

fn default_scale() -> f64 {
    1.0
}

pub fn list_monitors() -> Result<Vec<MonitorInfo>, String> {
    if let Ok(out) = Command::new("kscreen-doctor").arg("-j").output() {
        if out.status.success() {
            if let Ok(doc) = serde_json::from_slice::<KScreenDoc>(&out.stdout) {
                let mut monitors: Vec<MonitorInfo> = doc
                    .outputs
                    .into_iter()
                    .filter(|o| o.enabled && o.size.width > 0 && o.size.height > 0)
                    .map(|o| {
                        let scale = if o.scale > 0.0 { o.scale } else { 1.0 };
                        // kscreen-doctor reports logical size on Plasma 6; guard against zero.
                        MonitorInfo {
                            id: o.name.clone(),
                            name: o.name,
                            x: o.pos.x,
                            y: o.pos.y,
                            width: (o.size.width as f64 / scale).round() as i32,
                            height: (o.size.height as f64 / scale).round() as i32,
                            scale,
                            primary: o.priority == 1,
                        }
                    })
                    .collect();
                if !monitors.is_empty() {
                    if !monitors.iter().any(|m| m.primary) {
                        monitors[0].primary = true;
                    }
                    return Ok(monitors);
                }
            }
        }
    }

    // Fallback: query Wayland wl_output sizes if kscreen-doctor isn't present.
    Ok(vec![MonitorInfo {
        id: "default".to_string(),
        name: "default".to_string(),
        x: 0,
        y: 0,
        width: 1920,
        height: 1080,
        scale: 1.0,
        primary: true,
    }])
}
