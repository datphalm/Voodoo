// On-load agent for the bundled fixture or one approved Counter class.
// No attach entry point, user-selected fields or memory addresses.
#include <stdatomic.h>
#include <stdio.h>
#include <string.h>
#include <jvmti.h>
#include <Fixture.h>

static jvmtiEnv *ti;
static jfieldID level_id, score_id;
static int external;
static jint class_count, jvmti_version;
static const jlong player_tag = 0x56445031;
static atomic_int gc_events;

static void JNICALL gc_finish(jvmtiEnv *env) {
    (void)env;
    atomic_fetch_add_explicit(&gc_events, 1, memory_order_relaxed);
}

static int ok(jvmtiError error, const char *operation) {
    if (error == JVMTI_ERROR_NONE) return 1;
    fprintf(stderr, "%s returned JVMTI error %d\n", operation, error);
    return 0;
}
#define CHECK(method, ...) ok((*ti)->method(ti, __VA_ARGS__), #method)

JNIEXPORT jint JNICALL Agent_OnLoad(JavaVM *vm, char *options, void *reserved) {
    (void)reserved;
    if ((options && *options) ||
        (*vm)->GetEnv(vm, (void **)&ti, JVMTI_VERSION_1_2) != JNI_OK)
        return JNI_ERR;
    jvmtiCapabilities capabilities = {0};
    capabilities.can_tag_objects = 1;
    capabilities.can_generate_garbage_collection_events = 1;
    jvmtiEventCallbacks callbacks = {0};
    callbacks.GarbageCollectionFinish = gc_finish;
    if (!CHECK(GetVersionNumber, &jvmti_version) ||
        !CHECK(AddCapabilities, &capabilities) ||
        !CHECK(SetEventCallbacks, &callbacks, sizeof(callbacks)) ||
        !CHECK(SetEventNotificationMode, JVMTI_ENABLE, JVMTI_EVENT_GARBAGE_COLLECTION_FINISH, NULL))
        return JNI_ERR;
    return JNI_OK;
}

static void release(void *data) {
    if (data) CHECK(Deallocate, (unsigned char *)data);
}

static void fail(JNIEnv *env, const char *reason) {
    if ((*env)->ExceptionCheck(env)) return;
    jclass type = (*env)->FindClass(env, "java/lang/IllegalStateException");
    if (type) (*env)->ThrowNew(env, type, reason);
}

// Derive the IDs from JVMTI's actual field tables, validating class signature,
// field type and the static flag before using either ID through JNI.
static jfieldID find_int(jclass type, const char *signature, const char *field, int is_static) {
    char *class_name = NULL;
    if (!CHECK(GetClassSignature, type, &class_name, NULL)) return NULL;
    int matches = !strcmp(class_name, signature);
    release(class_name);
    if (!matches) return NULL;
    jfieldID *fields = NULL, result = NULL;
    jint count = 0;
    if (!CHECK(GetClassFields, type, &count, &fields)) return NULL;
    for (jint i = 0; i < count; ++i) {
        char *name = NULL, *kind = NULL;
        jint flags;
        int valid = CHECK(GetFieldName, type, fields[i], &name, &kind, NULL) &&
                    CHECK(GetFieldModifiers, type, fields[i], &flags);
        if (valid && !strcmp(name, field) && !strcmp(kind, "I") &&
            !!(flags & 0x0008) == is_static) result = fields[i];
        release(name);
        release(kind);
        if (!valid) {
            result = NULL;
            break;
        }
    }
    release(fields);
    return result;
}

static jint JNICALL tag_instance(jlong class_tag, jlong size, jlong *tag, jint length, void *data) {
    (void)class_tag;
    (void)size;
    (void)length;
    ++*(jint *)data;
    *tag = player_tag;
    return JVMTI_VISIT_OBJECTS;
}

JNIEXPORT void JNICALL Java_Fixture_discover(JNIEnv *env, jclass bridge, jclass player,
                                            jboolean launched) {
    if (!ti || level_id || score_id || (*env)->EnsureLocalCapacity(env, 4096) < 0) {
        fail(env, "invalid JVMTI discovery state");
        return;
    }
    jclass *classes = NULL;
    if (!CHECK(GetLoadedClasses, &class_count, &classes)) {
        fail(env, "GetLoadedClasses failed");
        return;
    }
    external = launched == JNI_TRUE;
    jclass root = external ? player : bridge;
    for (jint i = 0; i < class_count; ++i) {
        if ((*env)->IsSameObject(env, root, classes[i]))
            level_id = find_int(classes[i], external ? "LCounter;" : "LFixture;", "level", 1);
        if ((*env)->IsSameObject(env, player, classes[i]))
            score_id = find_int(classes[i], external ? "LCounter;" : "LFixture$Player;", "score", 0);
        (*env)->DeleteLocalRef(env, classes[i]);
    }
    release(classes);
    if (!level_id || !score_id) {
        fail(env, "fixture classes or int fields missing");
        return;
    }
    // The target contract permits precisely one instance of this type.
    jvmtiHeapCallbacks callbacks = {0};
    callbacks.heap_iteration_callback = tag_instance;
    jint matches = 0;
    if (!CHECK(IterateThroughHeap, 0, player, &callbacks, &matches) || matches != 1)
        fail(env, "expected exactly one player on the heap");
}

JNIEXPORT jlongArray JNICALL Java_Fixture_inspect(JNIEnv *env, jclass bridge, jobject live,
                                                  jint mask, jint level, jint score) {
    if (!ti || !level_id || !score_id || mask < 0 || mask > 3) {
        fail(env, "invalid JVM fixture transaction");
        return NULL;
    }
    jint count = 0;
    jobject *found = NULL;
    if (!CHECK(GetObjectsWithTags, 1, &player_tag, &count, &found, NULL)) {
        fail(env, "tag lookup failed");
        return NULL;
    }
    // JVMTI returns local references. They expire when this call returns.
    jobject player = count == 1 ? found[0] : NULL;
    release(found);
    jlong tag = 0;
    if (!player || !(*env)->IsSameObject(env, player, live) ||
        !CHECK(GetTag, player, &tag) || tag != player_tag) {
        fail(env, "player tag no longer resolves to the original object");
        return NULL;
    }

    jclass root = external ? (*env)->GetObjectClass(env, player) : bridge;
    if (!root) return NULL;
    jlongArray result = (*env)->NewLongArray(env, 7);
    if (!result) return NULL;
    if (mask & 1) (*env)->SetStaticIntField(env, root, level_id, level);
    if ((*env)->ExceptionCheck(env)) return NULL;
    if (mask & 2) (*env)->SetIntField(env, player, score_id, score);
    if ((*env)->ExceptionCheck(env)) return NULL;
    jlong state[] = {
        (*env)->GetStaticIntField(env, root, level_id),
        (*env)->GetIntField(env, player, score_id),
        class_count, count, tag, atomic_load_explicit(&gc_events, memory_order_relaxed),
        jvmti_version
    };
    (*env)->SetLongArrayRegion(env, result, 0, 7, state);
    return result;
}
