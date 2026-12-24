package app.pinky.companion

/**
 * Which touches the card for an approval or a handoff takes (Overlays). The
 * card comes up by itself at the bottom of the screen, over the app the
 * person is using and its keyboard. A touch that begins just after it came,
 * or after the next approval took its place, was meant for what was there
 * before: the card ignores it, until the finger lifts.
 */
class CardTouches {

    private var since = 0L
    private var early = false

    /** An approval came onto the card at now. Times are SystemClock.uptimeMillis's. */
    fun cameUp(now: Long) {
        since = now
    }

    /** Whether the card ignores an event of a touch at time at; down when the touch begins with it. */
    fun ignores(down: Boolean, at: Long): Boolean {
        if (down) early = at - since < WAIT_MS
        return early
    }

    companion object {
        /** As long as desktop Pinky's approvals wait for a click (ui/panel.go). */
        const val WAIT_MS = 500L
    }
}
