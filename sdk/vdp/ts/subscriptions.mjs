import { emit, Fault } from "./vdp.mjs";
function object(value) {
    return typeof value === "object" && value !== null && !Array.isArray(value);
}
function cell(value) {
    return object(value) && Object.keys(value).length === 2 &&
        typeof value.node === "string" && !!value.node && typeof value.name === "string" && !!value.name;
}
// Serialize delivery on the dispatch thread. Once handle returns from
// state.unsubscribe, no queued notification can follow its acknowledgement.
export class Subscriptions {
    methods = ["state.subscribe", "state.unsubscribe"];
    active = new Map();
    matches;
    sequence = 0;
    constructor(matches) { this.matches = matches; }
    handle(method, p) {
        const { id, filter } = p;
        if (typeof id !== "string" || !id || Buffer.byteLength(id) > 128)
            throw new Fault(-32602, "invalid subscription ID");
        if (method === "state.unsubscribe") {
            if (Object.keys(p).length !== 1 || !this.active.delete(id))
                throw new Fault(-32602, "unknown subscription");
            return {};
        }
        if (method !== "state.subscribe")
            throw new Fault(-32601, "unsupported method");
        if (Object.keys(p).length !== 2 || this.active.size >= 64 || this.active.has(id) ||
            !object(filter) || !object(filter.selector) ||
            Object.keys(filter).some(k => !["selector", "topics", "cells"].includes(k)))
            throw new Fault(-32602, "invalid subscription");
        const { selector, topics = [], cells = [] } = filter;
        if (!Array.isArray(topics) || !topics.every(t => typeof t === "string" && t) ||
            !Array.isArray(cells) || !cells.every(cell))
            throw new Fault(-32602, "invalid filter");
        this.active.set(id, { selector, topics, cells });
        return {};
    }
    publish(topic, node, cell, data) {
        const event = { topic, node, cell, data, sequence: ++this.sequence };
        for (const [id, filter] of this.active) {
            if (filter.topics.length && !filter.topics.some(t => t === topic ||
                (t.endsWith("*") && topic.startsWith(t.slice(0, -1)))))
                continue;
            if (filter.cells.length && !filter.cells.some(c => c.node === node && c.name === cell))
                continue;
            if (this.matches(filter.selector, node))
                emit(id, event);
        }
    }
    close() { this.active.clear(); }
}
