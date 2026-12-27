package org.vigara.mobile

import org.junit.Assert.*
import org.junit.Test
import org.vigara.mobile.ui.screens.*

class EditorTest {
    private val keys = ComposeKeys(setOf("services"), setOf("image"))
    @Test fun checksSyntaxAndComposeKeys() {
        assertNull(diagnoseYaml("services:\n  app:\n    image: demo\n    x-note: hi", keys))
        assertEquals(2, diagnoseYaml("services:\n  app:\n    iamge: demo", keys)?.line)
        assertNotNull(diagnoseYaml("services: [", keys))
        assertNotNull(diagnoseYaml("services: {}\nservices: {}", keys))
        assertNull(diagnoseYaml("other: value", null))
    }
}
