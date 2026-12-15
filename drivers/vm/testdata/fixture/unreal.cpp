// Reduced Win64 Unreal reflection ABI conformance harness. Small chunks and
// short FNamePool blocks exercise both indexes without a retail engine.
#include "abi.hpp"
#include <cstring>

namespace {
using namespace abi;

struct FName {
    uint32_t comparisonIndex{};
    uint32_t number{};
};

class FNamePool {
    // The high word selects a block. The low word is a two-byte entry index.
    std::array<std::array<unsigned char, 64>, 8> blocks{};
    std::array<size_t, 8> used{};
    size_t block{};
    std::map<Text, FName> indexed;
public:
    FName intern(View name) {
        check(identifier(name));
        if (auto it = indexed.find(Text(name)); it != indexed.end()) return it->second;
        size_t bytes = (sizeof(uint16_t) + name.size() + 1) & ~size_t{1};
        check(bytes <= blocks.front().size());
        if (used[block] + bytes > blocks[block].size()) {
            ++block;
            check(block < blocks.size());
        }
        size_t offset = used[block];
        auto *entry = blocks[block].data() + offset;
        uint16_t header = static_cast<uint16_t>(name.size() << 6); // ANSI entry
        std::memcpy(entry, &header, sizeof header);
        std::memcpy(entry + sizeof header, name.data(), name.size());
        used[block] += bytes;
        FName result{static_cast<uint32_t>((block << 16) | (offset / 2)), 0};
        indexed.emplace(name, result);
        return result;
    }
    View resolve(FName name) const {
        size_t b = name.comparisonIndex >> 16;
        size_t offset = (name.comparisonIndex & 0xffffu) * 2;
        check(!name.number && b <= block && offset + 2 <= used[b]);
        const auto *entry = blocks[b].data() + offset;
        uint16_t header;
        std::memcpy(&header, entry, sizeof header);
        size_t n = header >> 6;
        check(!(header & 1) && n && offset + 2 + n <= used[b]);
        return {reinterpret_cast<const char*>(entry + 2), n};
    }
    size_t count() const { return indexed.size(); }
    size_t blockCount() const { return block + 1; }
};

struct UClass;
struct UObject {
    const void *vtable{};
    uint32_t flags{};
    int32_t internalIndex{};
    UClass *classPrivate{};
    FName namePrivate{};
    UObject *outerPrivate{};
};
static_assert(sizeof(UObject) == 40);

struct FProperty {
    FName name;
    Kind kind;
    size_t offsetInternal;
    uint32_t elementSize;
    FProperty *next{};
};

struct UClass {
    UObject object;
    UClass *superStruct{};
    FProperty *childProperties{};
    size_t propertiesSize{};
};

struct FUObjectItem {
    UObject *object{};
    uint32_t flags{};
    int32_t clusterRootIndex{-1};
    uint32_t serialNumber{};
};

struct FUObjectArray {
    static constexpr size_t perChunk = 2;
    std::array<FUObjectItem *, 2> chunks;
    size_t count{};
    void add(UObject &obj) {
        check(count < perChunk * chunks.size());
        obj.internalIndex = static_cast<int32_t>(count);
        chunks[count / perChunk][count % perChunk] = {&obj, 0, -1, uint32_t(count + 1)};
        ++count;
    }
    UObject &at(size_t index) const {
        check(index < count);
        auto &item = chunks[index / perChunk][index % perChunk];
        check(item.object && item.object->internalIndex == int32_t(index) &&
              item.serialNumber != 0 && item.object->classPrivate);
        return *item.object;
    }
};

struct UWorld { UObject base; int32_t level{7}; };
struct APlayer {
    UObject base;
    int32_t score{100};
    bool active{true};
    Text displayName{"Player"};
    Fixed loadout{1, 2, 3, 4};
    Dynamic inventory{10, 20};
};
using FVector = Vec3;
struct USceneComponent { UObject base; float x{1.5f}, y{}, z{}; FVector velocity{}; };
struct UAbilityComponent { UObject base; bool enabled{true}; };

class Unreal {
    FNamePool names;
    FProperty level{names.intern("level"), Kind::Int32, offsetof(UWorld, level), sizeof(int32_t)};
    FProperty inventory{names.intern("inventory"), Kind::DynamicArray, offsetof(APlayer, inventory), sizeof(Dynamic)};
    FProperty loadout{names.intern("loadout"), Kind::FixedArray, offsetof(APlayer, loadout), sizeof(Fixed), &inventory};
    FProperty displayName{names.intern("displayName"), Kind::String, offsetof(APlayer, displayName), sizeof(Text), &loadout};
    FProperty active{names.intern("active"), Kind::Boolean, offsetof(APlayer, active), sizeof(bool), &displayName};
    FProperty score{names.intern("score"), Kind::Int32, offsetof(APlayer, score), sizeof(int32_t), &active};
    FProperty velocity{names.intern("velocity"), Kind::Vector, offsetof(USceneComponent, velocity), sizeof(FVector)};
    FProperty z{names.intern("z"), Kind::Single, offsetof(USceneComponent, z), sizeof(float), &velocity};
    FProperty y{names.intern("y"), Kind::Single, offsetof(USceneComponent, y), sizeof(float), &z};
    FProperty x{names.intern("x"), Kind::Single, offsetof(USceneComponent, x), sizeof(float), &y};
    FProperty enabled{names.intern("enabled"), Kind::Boolean, offsetof(UAbilityComponent, enabled), sizeof(bool)};

    UClass baseClass{}, worldClass{}, playerClass{}, sceneClass{}, abilityClass{};
    UWorld world{};
    APlayer player{};
    USceneComponent transform{};
    UAbilityComponent component{};
    std::array<FUObjectItem, 2> first{}, second{};
    FUObjectArray gObjects{{first.data(), second.data()}};

    template<class T>
    void append(T &obj, UClass &type, View klass, View id, UObject *outer, FProperty &fields) {
        type.object.namePrivate = names.intern(klass);
        type.superStruct = &baseClass;
        type.childProperties = &fields;
        type.propertiesSize = sizeof(T);
        obj.base.classPrivate = &type;
        obj.base.namePrivate = names.intern(id);
        obj.base.outerPrivate = outer;
        gObjects.add(obj.base);
    }

    template<class T>
    void properties(Node &node, T &obj, std::initializer_list<Slot> members) {
        std::set<const UClass*> lineage;
        std::set<const FProperty*> chain;
        for (auto *cls = obj.base.classPrivate; cls; cls = cls->superStruct) {
            check(lineage.insert(cls).second && cls->propertiesSize <= sizeof(T));
            for (auto *p = cls->childProperties; p; p = p->next) {
                check(chain.insert(p).second && p->offsetInternal < cls->propertiesSize);
                node.bind(obj, names.resolve(p->name), p->kind, p->offsetInternal, p->elementSize, members);
            }
        }
        check(node.fields.size() == members.size());
    }
public:
    Unreal() {
        baseClass.object.namePrivate = names.intern("UObject");
        baseClass.propertiesSize = sizeof(UObject);
        append(world, worldClass, "UWorld", "root", nullptr, level);
        append(player, playerClass, "APlayer", "player", &world.base, score);
        append(transform, sceneClass, "USceneComponent", "transform", &player.base, x);
        append(component, abilityClass, "UAbilityComponent", "component", &player.base, enabled);
    }

    Graph enumerate() {
        Graph graph{"unreal", {}, {}};
        for (size_t i = 0; i < gObjects.count; ++i) {
            auto &o = gObjects.at(i);
            View parent;
            if (auto *outer = o.outerPrivate) {
                check(&gObjects.at(outer->internalIndex) == outer);
                parent = names.resolve(outer->namePrivate);
            }
            auto &node = graph.add(names.resolve(o.namePrivate), parent,
                                   names.resolve(o.classPrivate->object.namePrivate));
            if (&o == &world.base && o.classPrivate == &worldClass)
                properties(node, world, {&world.level});
            else if (&o == &player.base && o.classPrivate == &playerClass)
                properties(node, player, {&player.score, &player.active, &player.displayName,
                                          &player.loadout, &player.inventory});
            else if (&o == &transform.base && o.classPrivate == &sceneClass)
                properties(node, transform, {&transform.x, &transform.y, &transform.z, &transform.velocity});
            else if (&o == &component.base && o.classPrivate == &abilityClass)
                properties(node, component, {&component.enabled});
            else check(false);
        }
        graph.counts = {{"chunks", gObjects.chunks.size()}, {"names", names.count()},
                        {"nameBlocks", names.blockCount()}, {"objectsPerChunk", gObjects.perChunk}};
        return graph;
    }
};
} // namespace

int main(int argc, char **) { return abi::serve<Unreal>(argc); }
