package app.pinky.companion

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class BatteryRulesTest {

    @Test
    fun onlySamsungsOwnSystemFreezes() {
        assertTrue(BatteryRules.freezes("samsung", lineage = false))
        assertTrue(BatteryRules.freezes("Samsung", lineage = false))
        assertFalse(BatteryRules.freezes("samsung", lineage = true))
        for (m in listOf("Google", "Xiaomi", "OnePlus", "")) assertFalse(m, BatteryRules.freezes(m, lineage = false))
    }

    private fun shown(
        freezes: Boolean = false,
        unrestricted: Boolean = false,
        autostart: Boolean = false,
        ready: Boolean = true,
        setUp: Boolean = true,
        running: Boolean = false,
        putOff: Boolean = false,
    ) = BatteryRules.cardShown(freezes, unrestricted, autostart, ready, setUp, running, putOff)

    @Test
    fun aPhoneThatFreezesPinkyNeedsNoSetup() {
        // Used from a computer only: no model or key, and the service is off between tasks.
        assertTrue(shown(freezes = true, ready = false, setUp = false))
        assertTrue(shown(freezes = true, ready = true, setUp = false))
        assertTrue(shown(freezes = true, ready = false, setUp = true))
        assertTrue(shown(freezes = true))
        assertFalse(shown(freezes = true, setUp = false, unrestricted = true))
        assertFalse(shown(freezes = true, setUp = false, running = true))
        assertFalse(shown(freezes = true, setUp = false, putOff = true))
    }

    @Test
    fun otherPhonesKeepTheirCondition() {
        for (i in 0 until 64) {
            fun bit(n: Int) = i shr n and 1 == 1
            val want = bit(0) && bit(1) && !bit(2) && !bit(3) && (!bit(4) || bit(5))
            assertEquals(
                "case $i",
                want,
                shown(ready = bit(0), setUp = bit(1), running = bit(2), putOff = bit(3), unrestricted = bit(4), autostart = bit(5)),
            )
        }
    }

    @Test
    fun speaksOfAComputerOnlyWithoutTasksOnThePhone() {
        assertTrue(BatteryRules.forComputer(freezes = true, setUp = false))
        assertFalse(BatteryRules.forComputer(freezes = true, setUp = true))
        assertFalse(BatteryRules.forComputer(freezes = false, setUp = false))
    }
}
