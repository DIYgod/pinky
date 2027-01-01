package app.pinky.companion

/**
 * When the task screen shows its "Keep Pinky running" card, and in which
 * words. Plain Kotlin, so that unit tests check it without a phone.
 */
object BatteryRules {

    /**
     * Whether a phone's maker freezes Pinky in the background unless its
     * battery use is unrestricted, also while a computer uses it (Samsung,
     * GitHub issue #489). The same rule as the computer's (freezesApps in
     * internal/driver/android/battery.go): LineageOS on a Samsung phone
     * keeps the maker's name, not its system.
     */
    fun freezes(manufacturer: String, lineage: Boolean): Boolean =
        manufacturer.equals("samsung", ignoreCase = true) && !lineage

    /**
     * Whether the card shows. On a phone that freezes Pinky it does not wait
     * for tasks on the phone to be set up, nor for the service, which is off
     * while no agent works: a computer's tasks suffer too. On other phones
     * it is for Pinky's own long tasks, once it is set up for them.
     */
    fun cardShown(
        freezes: Boolean,
        unrestricted: Boolean,
        autostart: Boolean, // the vendor has an autostart switch, whose state cannot be read
        ready: Boolean,
        setUp: Boolean,
        running: Boolean,
        putOff: Boolean,
    ): Boolean = when {
        running || putOff -> false
        freezes && !unrestricted -> true
        else -> ready && setUp && (!unrestricted || autostart)
    }

    /** Whether the card speaks of a computer's tasks instead of Pinky's own on the phone. */
    fun forComputer(freezes: Boolean, setUp: Boolean): Boolean = freezes && !setUp
}
