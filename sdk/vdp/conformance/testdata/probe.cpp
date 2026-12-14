#include "../../cpp/vdp.hpp"

int main() {
    int restored = 0;
    bool broken = false;
    int status = vdp::serve("demo", {"state.subscribe","graph.query"},
        [&](vdp::view method, const vdp::fields&) -> std::string {
            if (method == "vdp.close") ++restored;
            if (method == "state.subscribe")
                vdp::emit(R"({"subscription":"watch","event":{"sequence":1,"topic":"sample"}})");
            if (method == "graph.query") {
                broken = true;
                return R"(true,"extra":42)";
            }
            return "{}";
        });
    return restored == 1 && (status != 0) == broken ? 0 : 1;
}
