package org.vigara.mobile

import org.junit.Assert.assertEquals
import org.junit.Test
import org.vigara.mobile.ui.screens.changedLines

class StackToolsTest {
    @Test fun comparesOnlyChangedRegion() {
        assertEquals("Line 2\n− old\n+ new\n", changedLines("same\nold\nend", "same\nnew\nend"))
        assertEquals("Line 2\n+ insert\n", changedLines("a\nb", "a\ninsert\nb"))
    }
}
