import assert from "node:assert/strict";
import {readFileSync} from "node:fs";
import test from "node:test";
import vm from "node:vm";

const script = new vm.Script(readFileSync(new URL("ax.js", import.meta.url), "utf8") + "\nrun(args)");
function tree(processes, args = ["42", "4", "16"]) {
    const Application = () => ({applicationProcesses: {whose: () => () => processes}});
    return JSON.parse(script.runInNewContext({Application, args}));
}
const control = (role, name, children = []) => ({
    role: () => role, subrole: () => "", name: () => name, uiElements: () => children
});
const processFor = (...items) => ({unixId: () => 42, windows: () => items});

test("AX skips vanished nodes without exposing protected labels or other processes", () => {
    const forbidden = () => assert.fail("unexpected access");
    const secure = {name: forbidden, uiElements: forbidden};
    const vanished = () => { throw Object.assign(new Error("gone"), {errorNumber: -1728}); };
    const parent = control("AXWindow", "Untitled", [
        {role: vanished},
        {...control("AXTextField"), subrole: () => "AXSecureTextField", ...secure},
        {...control("AXSecureTextField"), ...secure},
        control("AXTextField", "ok"),
    ]);
    const nodes = tree([{unixId: () => 99, windows: forbidden}, {unixId: vanished}, processFor(parent)]);
    assert.deepEqual(nodes.map(n => n.name), ["Untitled", "", "", "ok"]);
    assert.ok(nodes[1].attributes.protected && nodes[2].attributes.protected);
    assert.equal(nodes[3].parent, nodes[0].id);
    assert.equal(nodes[3].id, "42.0.3");
    assert.equal(nodes[3].role, "edit");
});

test("AX preserves permission failures and bounds depth, node count and names", () => {
    const denied = () => { throw Object.assign(new Error("denied"), {errorNumber: -1743}); };
    assert.throws(() => tree([{unixId: () => 42, windows: denied}]), /denied/);
    const win = control("AXWindow", "x".repeat(2048), [control("AXButton", "Save")]);
    const processes = [processFor(win, win)];
    assert.equal(tree(processes, ["42", "0", "12"]).length, 2);
    assert.equal(tree(processes, ["42", "3", "1"]).length, 1);
    assert.equal(tree(processes)[0].name.length, 512);
    assert.equal(tree([processFor(control("a".repeat(300), ""))])[0].role.length, 128);
});
