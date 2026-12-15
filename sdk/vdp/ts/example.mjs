import { pathToFileURL } from "node:url";
import { Fault, serve } from "./vdp.mjs";
let power = false, revision = 0;
const undo = [];
function rollback() {
    power = undo.pop().before;
    revision++;
}
export function handle(method, p) {
    const state = { name: "power", value: power, writable: true, revision };
    const ref = (method === "state.write" ? p.cell : p);
    const known = ref?.node === "lamp" && ref?.name === "power" && Object.keys(ref).length === 2;
    switch (method) {
        case "graph.query":
            return [{ id: "lamp", provider: "demo", kind: "vdp", name: "Lamp",
                    role: "switch", cells: [state], revision }];
        case "state.read":
            if (known)
                return state;
            break;
        case "state.write":
            if (known && typeof p.value === "boolean" &&
                Object.keys(p).length === (p.expected === undefined ? 2 : 3) &&
                (p.expected === undefined || p.expected === revision)) {
                if (undo.length >= 4096)
                    throw new Fault(-32000, "rollback journal full");
                const id = String(++revision);
                undo.push({ id, before: power });
                power = p.value;
                return { undoId: id, value: power };
            }
            break;
        case "rollback":
            if (undo.length && Object.keys(p).length === 1 && p.undoId === undo.at(-1).id) {
                rollback();
                return { restored: true };
            }
            break;
        default:
            throw new Fault(-32601, "unsupported method");
    }
    throw new Fault(-32602, "invalid parameters");
}
export const methods = ["graph.query", "state.read", "state.write", "rollback"];
export function restore() {
    while (undo.length)
        rollback();
}
if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href)
    serve("demo", methods, handle, restore);
