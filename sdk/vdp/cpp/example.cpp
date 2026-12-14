#include "vdp.hpp"
#include <vector>
#include <csignal>

int main() {
    using namespace vdp;
#ifdef SIGPIPE
    std::signal(SIGPIPE, SIG_IGN);
#endif
    bool power = false;
    std::uint64_t revision = 0;
    std::vector<std::pair<std::string, bool>> undo;
    auto rollback = [&] { power = undo.back().second; undo.pop_back(); revision++; };
    auto known = [](const fields& f) { return text(get(f,"node")) == "lamp" && text(get(f,"name")) == "power"; };
    return serve("demo", {"graph.query", "state.read", "state.write", "rollback"},
        [&](view method, const fields& p) -> std::string {
            auto rev = std::to_string(revision);
            auto state = std::string(R"({"name":"power","writable":true,"value":)") +
                (power ? "true" : "false") + R"(,"revision":)" + rev + "}";
            if (method == "graph.query")
                return R"([{"id":"lamp","provider":"demo","kind":"vdp","role":"switch","name":"Lamp","cells":[)" +
                    state + R"(],"revision":)" + rev + "}]";
            if (method == "state.read") {
                if (!known(p)) throw invalid;
                return state;
            }
            if (method == "state.write") {
                auto value = get(p,"value");
                if (!known(object(get(p,"cell"))) || (value!="true" && value!="false") || undo.size()>=4096 ||
                    (p.contains("expected") && get(p,"expected")!=rev)) throw invalid;
                auto id = std::to_string(++revision);
                undo.emplace_back(id, power);
                power = value == "true";
                return R"({"undoId":")" + id + R"(","value":)" + std::string(value) + "}";
            }
            if (method == "rollback") {
                if (undo.empty() || undo.back().first != text(get(p,"undoId"))) throw invalid;
                rollback();
                return R"({"restored":true})";
            }
            if (method == "vdp.close") {
                while (!undo.empty()) rollback();
                return "{}";
            }
            throw unknown;
        });
}
