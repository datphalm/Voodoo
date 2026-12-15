"use strict";

const {test} = require("node:test");
const assert = require("node:assert/strict");
const {createSunskipper} = require("../docs/runner");
const {createPlayback} = require("../docs/play");

for (const hz of [30, 60, 120, 144]) {
  test("recover a crash at " + hz + " Hz and clear the same obstacle", () => {
    const game = createSunskipper(), player = createPlayback(game);
    const initial = game.snapshot();
    player.act("jump");
    for (let i=0; i<6*hz; i++) player.advance(1/hz);
    const crash = game.snapshot();
    assert.equal(crash.phase, "crashed");
    assert.equal(player.seconds,3);
    player.act("rewind");
    player.advance(.5);
    assert.ok(player.rewinding);
    assert.equal(player.rewinds, 0);
    assert.equal(game.snapshot().tick,crash.tick-180);
    player.advance(.5);
    assert.ok(!player.rewinding);
    assert.equal(player.rewinds, 1);
    assert.equal(game.snapshot().tick,crash.tick-360);
    assert.equal(game.snapshot().phase,"running");
    for(let i=0;i<Math.round(hz*2.6);i++) player.advance(1/hz);
    player.act("jump");
    for(let i=0;i<hz;i++) player.advance(1/hz);
    assert.ok(game.snapshot().distance > crash.distance);
    assert.equal(game.snapshot().phase,"running");
    player.act("reset");
    assert.equal(player.rewinds, 0);
    assert.deepEqual(game.snapshot(),initial);
    assert.equal(player.seconds,0);
  });
}

test("pause, short history and reduced motion preserve actual options", () => {
  const game = createSunskipper(), player = createPlayback(game);
  player.act("rewind");
  assert.ok(!player.rewinding);
  assert.equal(player.rewinds, 0);
  player.act("gravity");
  player.act("night");
  player.act("jump");
  player.advance(.1);
  player.act("night");
  assert.equal(game.snapshot().night,false);
  player.act("pause");
  const paused = game.snapshot();
  player.advance(.1);
  assert.deepEqual(game.snapshot(), paused);
  player.act("rewind");
  player.advance(0,true);
  assert.equal(player.rewinds, 1);
  assert.equal(game.snapshot().phase,"paused");
  assert.equal(game.snapshot().tick,0);
  assert.equal(game.snapshot().gravity,.4);
  assert.equal(game.snapshot().night,true);
  player.act("pause");
  player.advance(.1);
  player.act("rewind");
  player.act("suspend");
  player.advance(1);
  assert.equal(player.rewinds, 2);
  assert.equal(game.snapshot().phase,"paused");
  player.act("pause");
  player.advance(.1);
  player.act("rewind");
  player.act("reset");
  assert.ok(!player.rewinding && !game.frozen);
  assert.equal(game.snapshot().phase,"ready");
});
