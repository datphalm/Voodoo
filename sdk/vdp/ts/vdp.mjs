import { readSync, writeSync } from "node:fs";
import { timingSafeEqual } from "node:crypto";
const limit = 1 << 20;
const utf8 = new TextDecoder("utf-8", { fatal: true, ignoreBOM: true });
export class Fault extends Error {
    code;
    constructor(code, message) {
        super(message);
        this.code = code;
    }
}
function read(n, eof = false) {
    const b = Buffer.allocUnsafe(n);
    for (let pos = 0; pos < n;) {
        const size = readSync(0, b, pos, n - pos, null);
        if (!size && pos === 0 && eof)
            return;
        if (!size)
            throw new Error("truncated frame");
        pos += size;
    }
    return b;
}
function request(data) {
    const source = utf8.decode(data);
    const req = JSON.parse(source);
    // JSON.parse normalizes duplicate names and rounds large integers.
    // Scan validated tokens for collisions and preserve the request ID literally.
    const scopes = [];
    let id = "", invalidInteger = false;
    for (const token of source.matchAll(/[\[\]{}]|"(?:[^"\\]|\\.)*"(\s*:)?/g)) {
        if (token[0] === "{" || token[0] === "[")
            scopes.push(new Set());
        else if (token[0] === "}" || token[0] === "]")
            scopes.pop();
        else {
            if (!token[1] && !token[0].includes("\\u"))
                continue;
            const name = JSON.parse(token[1] ? token[0].slice(0, -1) : token[0]);
            if (/[\uD800-\uDFFF]/u.test(name))
                throw new Error("invalid Unicode escape");
            if (!token[1])
                continue;
            const scope = scopes.at(-1);
            if (scope.has(name))
                throw new Error("duplicate key");
            scope.add(name);
            const tail = source.slice(token.index + token[0].length);
            if (scopes.length === 2 && (req.method === "vdp.hello" && name === "version" ||
                req.method === "state.write" && name === "expected")) {
                // Check the original number token before binary64 rounding.
                const integer = /^\s*(\d{1,20})\s*[,}]/.exec(tail)?.[1];
                invalidInteger = !integer || BigInt(integer) > 0xffffffffffffffffn;
                if (integer && name === "expected" && BigInt(integer) > BigInt(Number.MAX_SAFE_INTEGER))
                    req.params.expected = BigInt(integer);
            }
            if (scopes.length === 1 && name === "id") {
                id = /^\s*("(?:[^"\\]|\\.)*"|[^,}\s]+)/.exec(tail)?.[1] ?? "";
            }
        }
    }
    const method = req?.method, params = req?.params;
    if (req?.jsonrpc !== "2.0" || Object.keys(req).length !== 4 ||
        typeof method !== "string" || !method.length || /^\p{White_Space}|\p{White_Space}$/u.test(method) ||
        Buffer.byteLength(method) > 128 || !params || typeof params !== "object" ||
        Array.isArray(params) || !id || Buffer.byteLength(id) > 128 ||
        (id[0] !== '"' && (!/^-?\d+$/.test(id) || BigInt.asIntN(64, BigInt(id)) !== BigInt(id))))
        throw new Error("invalid request");
    return { id, invalidInteger, method, params: params };
}
// id is the already validated raw token, including quotes and escapes.
// Keep it out of the binary64 conversion and echo it exactly.
function send({ id, ...fields }) {
    const payload = JSON.stringify({ jsonrpc: "2.0", ...fields }, (key, value) => {
        if (typeof value === "number" && !Number.isFinite(value))
            throw new Error("invalid number");
        if (/[\uD800-\uDFFF]/u.test(key) || typeof value === "string" && /[\uD800-\uDFFF]/u.test(value))
            throw new Error("bad Unicode");
        return value;
    });
    const body = Buffer.from(id === undefined ? payload : payload.slice(0, -1) + ',"id":' + id + '}');
    if (body.length > limit)
        throw new Error("reply too large");
    const header = Buffer.allocUnsafe(4);
    header.writeUInt32LE(body.length);
    for (const buf of [header, body]) {
        for (let i = 0; i < buf.length;) {
            const n = writeSync(1, buf, i, buf.length - i);
            if (n === 0)
                throw new Error("short write");
            i += n;
        }
    }
}
export function emit(subscription, event) {
    if (!subscription || Buffer.byteLength(subscription) > 128)
        throw new Fault(-32602, "invalid subscription");
    try {
        send({ method: "event.emit", params: { subscription, event } });
    }
    catch {
        throw new StreamError();
    }
}
class StreamError extends Error {
}
export function serve(driver, methods, handle, restore) {
    if (!/^[a-zA-Z0-9_.-]{1,128}$/.test(driver) || driver === "." || driver === ".." ||
        methods.length !== new Set(methods).size ||
        methods.some(m => !m || m.trim() !== m || Buffer.byteLength(m) > 128) ||
        methods.includes("state.subscribe") !== methods.includes("state.unsubscribe"))
        throw new Error("invalid driver or capabilities");
    const session = process.env.VOODOO_VDP_SESSION ?? "";
    const token = process.env.VOODOO_VDP_TOKEN ?? "";
    if (!session || Buffer.byteLength(session) > 128 || Buffer.byteLength(token) < 16 ||
        Buffer.byteLength(token) > 512 || /[\r\n]/.test(session + token))
        throw new Error("invalid credentials");
    let ready = false;
    try {
        for (;;) {
            const n = read(4, true)?.readUInt32LE();
            if (n === undefined && ready)
                return;
            if (!n || n > limit)
                throw new Error("invalid frame size");
            const { id, invalidInteger, method, params: p } = request(read(n));
            if (!ready) {
                if (method !== "vdp.hello" || invalidInteger || Object.keys(p).length !== 3 || p.version !== 1 ||
                    p.session !== session || typeof p.token !== "string" ||
                    Buffer.byteLength(p.token) !== Buffer.byteLength(token) ||
                    !timingSafeEqual(Buffer.from(p.token), Buffer.from(token))) {
                    send({ id, error: { code: -32001, message: "unauthorized session" } });
                    process.exitCode = 1;
                    return;
                }
                ready = true;
                const capabilities = methods.map(name => ({ name, version: 1 }));
                send({ id, result: { driver, version: 1, capabilities } });
                continue;
            }
            try {
                if (invalidInteger || method === "vdp.close" && Object.keys(p).length)
                    throw new Fault(-32602, "invalid parameters");
                if (method === "vdp.close") {
                    ready = false;
                    try {
                        restore();
                    }
                    catch {
                        throw new Fault(-32000, "restore failed");
                    }
                    send({ id, result: {} });
                    return;
                }
                let result;
                try {
                    result = handle(method, p);
                }
                catch (error) {
                    if (error instanceof Fault)
                        throw error;
                    if (error instanceof StreamError)
                        throw error;
                    throw new Fault(-32000, "driver error");
                }
                send({ id, result: result ?? null });
            }
            catch (e) {
                if (!(e instanceof Fault))
                    throw e;
                send({ id, error: { code: e.code, message: e.message || "driver error" } });
                if (!ready) {
                    process.exitCode = 1;
                    return;
                }
            }
        }
    }
    catch {
        process.exitCode = 1;
    }
    finally {
        if (ready) {
            try {
                restore();
            }
            catch {
                process.exitCode = 1;
            }
        }
    }
}
