package app.pinky.companion

import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class CardTouchesTest {

    @Test
    fun aTouchAsTheCardComesUpIsIgnoredToItsEnd() {
        val t = CardTouches()
        t.cameUp(1_000)
        assertTrue(t.ignores(down = true, at = 1_050))
        // The finger lifts after the wait: still the touch meant for the app.
        assertTrue(t.ignores(down = false, at = 1_700))
        // The next touch is the person's answer.
        assertFalse(t.ignores(down = true, at = 1_900))
        assertFalse(t.ignores(down = false, at = 1_960))
    }

    @Test
    fun theNextApprovalOnTheCardWaitsAgain() {
        val t = CardTouches()
        t.cameUp(1_000)
        assertFalse(t.ignores(down = true, at = 1_500))
        assertFalse(t.ignores(down = false, at = 1_560))
        t.cameUp(1_600)
        assertTrue(t.ignores(down = true, at = 1_700)) // a double tap's second
        assertTrue(t.ignores(down = false, at = 1_750))
        assertFalse(t.ignores(down = true, at = 2_100))
    }
}
