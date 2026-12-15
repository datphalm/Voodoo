import { emit, serve } from "../../ts/vdp.mts";

let restored = 0, broken = false;
serve("demo", ["state.subscribe", "state.unsubscribe", "graph.query"], (method, params) => {
  if (method === "state.unsubscribe") return {};
  if (method === "state.subscribe") {
    emit(String(params.id), { sequence: 1, topic: "sample" });
    return {};
  }
  broken = true;
  return 42n; // JSON.stringify must fail before writing a partial reply.
}, () => { restored++; });
if (restored !== 1 || (process.exitCode === 1) !== broken) throw new Error("wrong cleanup or exit status");
process.exitCode = 0;
