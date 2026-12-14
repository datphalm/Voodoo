function run(argv) {
    const pid = Number(argv[0]), depth = Number(argv[1]), limit = Number(argv[2]);
    const system = Application("System Events");
    const processes = system.applicationProcesses.whose(pid ? {unixId: pid} : {visible: true})();
    const out = [];
    function walk(items, owner, parent, level) {
        for (let i = 0; i < items.length && out.length < limit; i++) {
            const item = items[i], id = (parent || String(owner)) + "." + i;
            const role = String(item.role() || "AXControl").replace(/^AX/, "").toLowerCase();
            const attributes = {pid: owner, framework: "AX"};
            let name = "";
            if (item.subrole() === "AXSecureTextField") {
                attributes.protected = true;
            } else {
                name = String(item.name() || "").slice(0, 512);
            }
            out.push({id, parent, name, role: role === "textfield" ? "edit" : role, attributes});
            if (!attributes.protected && level < depth && out.length < limit) walk(item.uiElements(), owner, id, level + 1);
        }
    }
    for (const proc of processes) {
        if (out.length >= limit) break;
        const owner = proc.unixId();
        if (!pid || pid === owner) walk(proc.windows(), owner, "", 0);
    }
    return JSON.stringify(out);
}
