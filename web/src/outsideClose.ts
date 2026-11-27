// When a pointer press closes a floating panel. A press outside closes it at
// once, except on a draggable element, which may start a drag onto the panel:
// there the decision waits. A click ends in pointerup and closes the panel; a
// native drag ends the pointer in pointercancel and leaves it open.
export function outsideClose(doc: EventTarget, close: () => void) {
  // The object form: Node (the tests) does not match a boolean on removal.
  const capture = { capture: true }

  function stopWaiting() {
    doc.removeEventListener('pointerup', onUp, capture)
    doc.removeEventListener('pointercancel', stopWaiting, capture)
  }

  function onUp() {
    stopWaiting()
    close()
  }

  function press(inside: boolean, draggable: boolean) {
    stopWaiting()
    if (inside) return
    if (!draggable) return close()
    doc.addEventListener('pointerup', onUp, capture)
    doc.addEventListener('pointercancel', stopWaiting, capture)
  }

  return { press, stopWaiting }
}
