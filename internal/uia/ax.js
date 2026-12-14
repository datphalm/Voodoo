function run(argv) {
    const pid = Number(argv[0]), depth = Number(argv[1]), limit = Number(argv[2]);
    const system = Application("System Events");
    const processes = system.applicationProcesses.whose(pid ? {unixId: pid} : {visible: true})();
    const out = [];
    // Windows and controls can disappear between enumeration and inspection.
    // Propagate permission and transport failures to the caller.
    function skipVanished(error) {
        const code = error && (error.errorNumber || error.number);
        if (code !== -1728 && code !== -1719) throw error;
    }
    function walk(items, owner, parent, level) {
        for (let i = 0; i < items.length && out.length < limit; i++) {
            const item = items[i], id = (parent || String(owner)) + "." + i;
            try {
                const role = String(item.role() || "AXControl").slice(0, 128).replace(/^AX/, "").toLowerCase();
                const attributes = {pid: owner, framework: "AX"};
                let name = "";
                if (role === "securetextfield" || item.subrole() === "AXSecureTextField") {
                    attributes.protected = true;
                } else {
                    name = String(item.name() || "").slice(0, 512);
                }
                out.push({id, parent, name, role: role === "textfield" ? "edit" : role, attributes});
                if (!attributes.protected && level < depth && out.length < limit) walk(item.uiElements(), owner, id, level + 1);
            } catch (error) {
                skipVanished(error);
            }
        }
    }
    for (const proc of processes) {
        if (out.length >= limit) break;
        try {
            const owner = proc.unixId();
            if (!pid || pid === owner) walk(proc.windows(), owner, "", 0);
        } catch (error) {
            skipVanished(error);
        }
    }
    return JSON.stringify(out);
}
