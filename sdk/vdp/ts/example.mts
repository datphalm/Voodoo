import { Fault, serve, type Params } from "./vdp.mts";

let power = false, revision = 0;
const undo: { id: string; before: boolean }[] = [];

function rollback() {
  power = undo.pop()!.before;
  revision++;
}

function handle(method: string, p: Params) {
  const state = { name: "power", value: power, writable: true, revision };
  const ref = (method === "state.write" ? p.cell : p) as Params;
  const known = ref?.node === "lamp" && ref?.name === "power";
  switch (method) {
    case "graph.query":
      return [{ id: "lamp", provider: "demo", kind: "vdp", name: "Lamp",
                role: "switch", cells: [state], revision }];
    case "state.read":
      if (known) return state;
      break;
    case "state.write":
      if (known && typeof p.value === "boolean" && undo.length < 4096 &&
          (p.expected === undefined || p.expected === revision)) {
        const id = String(++revision);
        undo.push({ id, before: power });
        power = p.value;
        return { undoId: id, value: power };
      }
      break;
    case "rollback":
      if (undo.length && p.undoId === undo.at(-1)!.id) {
        rollback();
        return { restored: true };
      }
      break;
    default:
      throw new Fault(-32601, "unsupported method");
  }
  throw new Fault(-32602, "invalid parameters");
}

serve("demo", ["graph.query", "state.read", "state.write", "rollback"],
      handle, () => { while (undo.length) rollback(); });
