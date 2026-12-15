// Run the lamp over stdio. Pass --events to enable cancellable watches.
import { handle, methods, restore } from "./example.mjs";
import { Subscriptions } from "./subscriptions.mjs";
import { serve } from "./vdp.mjs";
function matches(q, node) {
    return node === "lamp" && Object.keys(q).every(k => ["provider", "kind", "css", "attributes"].includes(k)) &&
        (q.provider === undefined || q.provider === "" || q.provider === "demo") &&
        (q.kind === undefined || q.kind === "" || q.kind === "vdp") &&
        (q.css === undefined || q.css === "" || q.css === "*" || q.css === "switch" || q.css === "switch[kind=vdp]") &&
        (q.attributes === undefined || JSON.stringify(q.attributes) === "{}");
}
function main(argv) {
    if (!argv.length)
        return serve("demo", methods, handle, restore);
    if (argv.length !== 1 || argv[0] !== "--events") {
        console.error("usage: example_driver.js [--events]");
        process.exitCode = 1;
        return;
    }
    const watches = new Subscriptions(matches);
    serve("demo", [...methods, ...watches.methods], (method, params) => {
        if (method === "state.subscribe" || method === "state.unsubscribe")
            return watches.handle(method, params);
        const result = handle(method, params);
        if (method === "state.write" || method === "rollback")
            watches.publish("lamp.power", "lamp", "power", handle("state.read", { node: "lamp", name: "power" }));
        return result;
    }, () => { watches.close(); restore(); });
}
main(process.argv.slice(2));
