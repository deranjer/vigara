package org.vigara.mobile

import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Test
import org.vigara.mobile.data.*

class InventoryTest {
    @Test fun followsPagesToDevice101() = runTest {
        val result = collectDevices { offset ->
            DevicePage((offset until minOf(offset + 100, 101)).map { Device(id = it.toString()) }, total = 101)
        }
        assertEquals("100", result.devices.last().id)
        assertEquals(101, result.total)
    }
}
