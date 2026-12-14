#pragma once
#include <stdint.h>

#define FIXTURE_APP "voodoo-gfx-fixture"
#define FIXTURE_LAYER "VK_LAYER_VOODOO_live"

// Shared only by the layer and the single-threaded offscreen test fixture.
typedef struct {
    uint64_t shader_creates, shader_destroys;
    uint64_t pipeline_creates, pipeline_destroys, pipeline_binds;
    uint64_t bound_pipeline;
} FixtureStats;
