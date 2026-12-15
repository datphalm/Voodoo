// Two independent fixture-owned scenes exercise reduced Mono and IL2CPP ABI
// layouts. Their metadata and object headers deliberately have different
// indirection. These are conformance harnesses for the adapter.
#include "abi.hpp"

namespace {
using namespace abi;

struct Description {
    const char *name;
    Kind kind;
    size_t offset, size;
};

struct Mono {
    struct Class;
    struct Domain;
    struct Type { Kind kind; size_t size; };
    struct ClassField { Type *type; const char *name; size_t offset; Class *parent; };
    struct Class {
        const char *name;
        std::array<Type, 5> types;
        std::array<ClassField, 5> fields;
        size_t count;
    };
    struct Image { const char *name; std::array<Class, 4> classes; };
    struct Assembly { Image *image; };
    struct Domain { std::array<Assembly*, 1> assemblies; };
    struct VTable { Class *klass; Domain *domain; };
    struct Object { VTable *vtable; void *synchronisation; };

    Image image{"Scene", {}};
    Assembly assembly{&image};
    Domain domain{{&assembly}};
    std::array<VTable, 4> tables{};

    Object describe(size_t index, const char *name, std::initializer_list<Description> fields) {
        Class &cls = image.classes.at(index);
        cls.name = name;
        for (const auto &d : fields) {
            auto &type = cls.types.at(cls.count);
            type = {d.kind, d.size};
            cls.fields.at(cls.count++) = {&type, d.name, d.offset, &cls};
        }
        tables.at(index) = {&cls, &domain};
        return {&tables[index], nullptr};
    }
    Class &resolve(Object object) {
        check(object.vtable && object.vtable->domain == &domain);
        for (auto *a : domain.assemblies) {
            for (auto &cls : a->image->classes) if (&cls == object.vtable->klass) return cls;
        }
        throw std::runtime_error("unknown Mono class");
    }
    static Description property(const Class &cls, size_t i) {
        const ClassField &f = cls.fields.at(i);
        check(f.parent == &cls && f.type == &cls.types.at(i));
        return {f.name, f.type->kind, f.offset, f.type->size};
    }
};

struct Il2Cpp {
    struct Class;
    struct FieldInfo {
        const char *name;
        Kind type;
        Class *parent;
        size_t offset, size;
        uint32_t token;
    };
    struct Class { const char *name; FieldInfo *fields; size_t count; };
    struct Image { const char *name; size_t typeStart, typeCount; };
    struct Assembly { Image *image; };
    struct Domain { Assembly *assemblies; size_t count; };
    struct Object { Class *klass; void *monitor; };

    std::array<Class, 4> classes{};
    std::array<FieldInfo, 11> fields{};
    size_t used{};
    Image image{"Scene", 0, classes.size()};
    Assembly assembly{&image};
    Domain domain{&assembly, 1};

    Object describe(size_t index, const char *name, std::initializer_list<Description> properties) {
        Class &cls = classes.at(index);
        check(used + properties.size() <= fields.size());
        cls = {name, fields.data() + used, properties.size()};
        for (const auto &d : properties) {
            uint32_t token = 0x04000001u + static_cast<uint32_t>(used);
            fields.at(used++) = {d.name, d.kind, &cls, d.offset, d.size, token};
        }
        return {&cls, nullptr};
    }
    Class &resolve(Object object) {
        for (size_t i = 0; i < domain.count; ++i) {
            const auto &img = *domain.assemblies[i].image;
            for (size_t j = 0; j < img.typeCount; ++j) {
                Class &cls = classes.at(img.typeStart + j);
                if (&cls == object.klass) return cls;
            }
        }
        throw std::runtime_error("unknown IL2CPP class");
    }
    Description property(const Class &cls, size_t i) {
        check(i < cls.count);
        const auto &field = cls.fields[i];
        check(field.parent == &cls && field.token >= 0x04000001u &&
              &fields.at(field.token - 0x04000001u) == &field);
        return {field.name, field.type, field.offset, field.size};
    }
};

template<class Runtime>
class Scene {
    using Header = typename Runtime::Object;
    static_assert(sizeof(Header) == 16);
    struct GameObject;
    using Vector3 = Vec3;
    struct Component { Header header; GameObject *gameObject; };
    struct Transform {
        Component component;
        Transform *parent;
        std::array<Transform*, 1> children;
        size_t childCount;
        float x, y, z;
        Vector3 velocity{};
    };
    struct Behaviour { Component component; bool enabled{true}; };
    struct GameObject {
        Header header;
        const char *id;
        std::array<Component*, 2> components;
        size_t count;
    };
    struct World { GameObject base; int32_t level{7}; };
    struct Player {
        GameObject base;
        int32_t score{100};
        bool active{true};
        Text displayName{"Player"};
        Fixed loadout{1, 2, 3, 4};
        Dynamic inventory{10, 20};
    };

    Runtime &runtime;
    World world{};
    Player player{};
    Transform rootTransform{}, playerTransform{};
    Behaviour behaviour{};

    template<class T>
    void object(Graph &graph, T &obj, Header header, View id, View parent,
                std::initializer_list<Slot> slots) {
        auto &cls = runtime.resolve(header);
        check(cls.count == slots.size());
        Node &node = graph.add(id, parent, cls.name);
        for (size_t i = 0; i < cls.count; ++i) {
            const auto d = runtime.property(cls, i);
            node.bind(obj, d.name, d.kind, d.offset, d.size, slots);
        }
    }

    void walk(Graph &graph, Transform &entry, Transform *parent) {
        auto *go = entry.component.gameObject;
        check(go && entry.parent == parent && go->count && go->count <= go->components.size() &&
              go->components.front() == &entry.component);
        if (go == &world.base && !parent) {
            object(graph, world, go->header, go->id, "", {&world.level});
        } else {
            check(go == &player.base && parent == &rootTransform);
            object(graph, player, go->header, go->id, parent->component.gameObject->id,
                   {&player.score, &player.active, &player.displayName, &player.loadout, &player.inventory});
        }
        for (size_t i = 0; i < go->count; ++i) {
            auto *c = go->components.at(i);
            check(c && c->gameObject == go);
            if (c == &entry.component) {
                object(graph, entry, c->header, parent ? "transform" : "rootTransform",
                       go->id, {&entry.x, &entry.y, &entry.z, &entry.velocity});
            } else {
                check(c == &behaviour.component);
                object(graph, behaviour, c->header, "component", go->id, {&behaviour.enabled});
            }
        }
        for (size_t i = 0; i < entry.childCount; ++i) {
            auto *child = entry.children.at(i);
            check(child && child->parent == &entry);
            walk(graph, *child, &entry);
        }
    }

public:
    explicit Scene(Runtime &r) : runtime(r) {
        world.base.header = r.describe(0, "WorldGameObject", {
            {"level", Kind::Int32, offsetof(World, level), sizeof(int32_t)}});
        player.base.header = r.describe(1, "PlayerGameObject", {
            {"score", Kind::Int32, offsetof(Player, score), sizeof(int32_t)},
            {"active", Kind::Boolean, offsetof(Player, active), sizeof(bool)},
            {"displayName", Kind::String, offsetof(Player, displayName), sizeof(Text)},
            {"loadout", Kind::FixedArray, offsetof(Player, loadout), sizeof(Fixed)},
            {"inventory", Kind::DynamicArray, offsetof(Player, inventory), sizeof(Dynamic)}});
        auto transformType = r.describe(2, "Transform", {
            {"x", Kind::Single, offsetof(Transform, x), sizeof(float)},
            {"y", Kind::Single, offsetof(Transform, y), sizeof(float)},
            {"z", Kind::Single, offsetof(Transform, z), sizeof(float)},
            {"velocity", Kind::Vector, offsetof(Transform, velocity), sizeof(Vector3)}});
        auto behaviourType = r.describe(3, "Behaviour", {
            {"enabled", Kind::Boolean, offsetof(Behaviour, enabled), sizeof(bool)}});
        rootTransform.component = {transformType, &world.base};
        rootTransform.children[0] = &playerTransform;
        rootTransform.childCount = 1;
        playerTransform.component = {transformType, &player.base};
        playerTransform.parent = &rootTransform;
        playerTransform.x = 1.5f;
        behaviour.component = {behaviourType, &player.base};
        world.base.id = "root";
        world.base.components[0] = &rootTransform.component;
        world.base.count = 1;
        player.base.id = "player";
        player.base.components = {&playerTransform.component, &behaviour.component};
        player.base.count = 2;
    }
    Graph enumerate() {
        Graph graph{"unity", {}, {}};
        walk(graph, rootTransform, nullptr);
        return graph;
    }
};

struct Unity {
    Mono mono;
    Il2Cpp il2cpp;
    Scene<Mono> managed{mono};
    Scene<Il2Cpp> aheadOfTime{il2cpp};

    Graph enumerate() {
        Graph graph = managed.enumerate();
        graph.mirror(aheadOfTime.enumerate());
        graph.counts["monoAssemblies"] = mono.domain.assemblies.size();
        graph.counts["il2cppAssemblies"] = il2cpp.domain.count;
        return graph;
    }
};
} // namespace

int main(int argc, char **) { return abi::serve<Unity>(argc); }
