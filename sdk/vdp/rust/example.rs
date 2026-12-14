use voodoo_vdp::{get, object, serve, text, Fields, INVALID, UNKNOWN};

fn main() -> std::io::Result<()> {
    let (mut power, mut rev) = (false, 0u64);
    let mut undo: Vec<(String, bool)> = Vec::new();
    let methods = ["graph.query", "state.read", "state.write", "rollback"];
    serve("demo", &methods, |method, p| {
        let known = |f: &Fields| text(get(f,"node")).as_deref()==Ok("lamp") &&
            text(get(f,"name")).as_deref()==Ok("power");
        let state = format!(r#"{{"name":"power","value":{power},"writable":true,"revision":{rev}}}"#);
        match method {
            "graph.query" => Ok(format!(r#"[{{"id":"lamp","provider":"demo","kind":"vdp","role":"switch","name":"Lamp","cells":[{state}],"revision":{rev}}}]"#)),
            "state.read" if known(p) => Ok(state),
            "state.write" => {
                let value = get(p,"value").parse::<bool>().map_err(|_| INVALID)?;
                if !known(&object(get(p,"cell"))?) || undo.len()>=4096 ||
                    (p.contains_key("expected") && get(p,"expected")!=rev.to_string()) { return Err(INVALID); }
                rev += 1;
                undo.push((rev.to_string(), power));
                power = value;
                Ok(format!(r#"{{"undoId":"{rev}","value":{power}}}"#))
            }
            "rollback" => {
                let id = text(get(p,"undoId"))?;
                if undo.last().map(|r| &r.0)!=Some(&id) { return Err(INVALID); }
                power = undo.pop().unwrap().1;
                rev += 1;
                Ok(r#"{"restored":true}"#.into())
            }
            "vdp.close" => {
                while let Some((_, before)) = undo.pop() { power = before; }
                Ok("{}".into())
            }
            "state.read" => Err(INVALID),
            _ => Err(UNKNOWN),
        }
    })
}
