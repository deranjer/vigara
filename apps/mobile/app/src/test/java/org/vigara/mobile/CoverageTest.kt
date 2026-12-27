package org.vigara.mobile

import org.junit.Assert.*
import org.junit.Test
import org.vigara.mobile.ui.screens.pathCovers

class CoverageTest {
    @Test fun respectsBoundariesAndPlatformCase() {
        assertTrue(pathCovers("/data/", "/data/volume"))
        assertFalse(pathCovers("/data", "/database"))
        assertFalse(pathCovers("/Data", "/data"))
        assertTrue(pathCovers("C:\\Data", "c:/data/child"))
        assertFalse(pathCovers("", "/data"))
    }
}
