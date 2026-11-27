import assert from 'node:assert/strict'
import test from 'node:test'
import { outsideClose } from '../src/outsideClose.ts'

function setup() {
  const doc = new EventTarget()
  const state = { closed: 0 }
  const outside = outsideClose(doc, () => state.closed++)
  const fire = (type) => doc.dispatchEvent(new Event(type))
  return { state, outside, fire }
}

test('a press inside keeps the panel open', () => {
  for (const draggable of [false, true]) {
    const { state, outside, fire } = setup()
    outside.press(true, draggable)
    fire('pointerup')
    assert.equal(state.closed, 0)
  }
})

test('a press outside closes the panel at once', () => {
  const { state, outside, fire } = setup()
  outside.press(false, false)
  assert.equal(state.closed, 1)
  fire('pointerup')
  assert.equal(state.closed, 1)
})

// A row, and the buttons and links inside it.
test('a click on a draggable element closes the panel on pointerup, once', () => {
  const { state, outside, fire } = setup()
  outside.press(false, true)
  assert.equal(state.closed, 0)
  fire('pointerup')
  assert.equal(state.closed, 1)
  fire('pointerup')
  assert.equal(state.closed, 1)
})

test('a drag keeps the panel open, also after later pointerups', () => {
  const { state, outside, fire } = setup()
  outside.press(false, true)
  fire('pointercancel')
  fire('pointerup')
  assert.equal(state.closed, 0)
})

test('stopWaiting drops the pending close', () => {
  const { state, outside, fire } = setup()
  outside.press(false, true)
  outside.stopWaiting()
  fire('pointerup')
  assert.equal(state.closed, 0)
})

test('a new press replaces the pending one', () => {
  const { state, outside, fire } = setup()
  outside.press(false, true)
  outside.press(true, false)
  fire('pointerup')
  assert.equal(state.closed, 0)
})
