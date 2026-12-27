package org.vigara.mobile.data

internal suspend fun collectDevices(fetch: suspend (Int) -> DevicePage): DevicePage {
    val devices = linkedMapOf<String, Device>()
    var offset = 0
    do {
        val page = fetch(offset)
        val before = devices.size
        for (device in page.devices) devices[device.id] = device
        offset += page.devices.size
        if (offset >= page.total) break
        if (devices.size == before) throw ApiException(0, "Device inventory changed. Refresh to try again.")
    } while (true)
    return DevicePage(devices.values.toList(), devices.size)
}

suspend fun VigaraApi.inventory() = collectDevices { offset ->
    get("/api/inventory/devices?limit=100&offset=$offset")
}
