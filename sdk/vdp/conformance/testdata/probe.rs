#[path = "../../rust/vdp.rs"]
mod vdp;

fn main() {
    let (mut restored, mut broken) = (0, false);
    let status = vdp::serve("demo", &["state.subscribe", "graph.query"], |method, _| {
        match method {
            "vdp.close" => restored += 1,
            "state.subscribe" => vdp::emit(r#"{"subscription":"watch","event":{"sequence":1,"topic":"sample"}}"#).unwrap(),
            "graph.query" => {
                broken = true;
                return Ok(r#"true,"extra":42"#.into());
            }
            _ => return Err(vdp::UNKNOWN),
        }
        Ok("{}".into())
    });
    assert_eq!(restored, 1);
    assert_eq!(status.is_err(), broken);
}
