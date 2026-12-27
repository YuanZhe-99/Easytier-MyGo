package com.github.yuanzhe_99.easytier_mygo.internal.androidvpn

import android.Manifest
import android.app.Activity
import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.BroadcastReceiver
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.content.pm.PackageManager
import android.content.pm.ServiceInfo
import android.net.ConnectivityManager
import android.net.LinkProperties
import android.net.Network
import android.net.NetworkCapabilities
import android.net.TrafficStats
import android.net.Uri
import android.net.VpnService
import android.net.wifi.WifiInfo
import android.net.wifi.WifiManager
import android.os.BatteryManager
import android.os.Build
import android.os.PowerManager
import android.os.UserManager
import android.provider.Settings
import android.system.OsConstants
import android.service.quicksettings.Tile
import android.service.quicksettings.TileService
import android.util.Log
import com.yuanzhe.easytiermygo.MyGoIdentityConsensus
import dev.mygo.HostImpl
import dev.mygo.Native
import dev.mygo.NativeCloser
import dev.mygo.PluginHost
import java.io.File
import org.json.JSONObject
import java.util.concurrent.CopyOnWriteArrayList
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import kotlin.coroutines.resume
import kotlinx.coroutines.suspendCancellableCoroutine

private const val TAG = "EasyTierMyGo"

/** Creates the VPN bridge for Go. */
fun makeVPN(): VPN = AndroidVPN

/** Events and the running service, shared by Go's bridge, the service and the tile. */
internal object BridgeHub {
    private const val MAX_PENDING = 32
    @Volatile private var listener: ((BridgeChannel) -> kotlin.Unit)? = null
    private val pending = ArrayDeque<BridgeChannel>()

    @Synchronized fun subscribe(onChannel: (BridgeChannel) -> kotlin.Unit): AutoCloseable {
        listener = onChannel
        while (pending.isNotEmpty()) {
            val ch = pending.removeFirst()
            runCatching { onChannel(ch) }.onFailure {
                runCatching { android.os.ParcelFileDescriptor.adoptFd(ch.fd.toInt()).close() }
            }
        }
        return NativeCloser {
            synchronized(this) {
                if (listener === onChannel) listener = null
            }
        }
    }

    @Synchronized fun deliver(ch: BridgeChannel): Boolean {
        val l = listener
        if (l != null) {
            l(ch)
            return true
        }
        if (pending.size >= MAX_PENDING) {
            return false
        }
        pending.addLast(ch)
        return true
    }
}

/** Events and the running service, shared by Go's bridge, the service and the tile. */
internal object VpnHub {
    private const val PREFS_NAME = "mygo_vpn_prefs"
    private const val PREF_SHOW_NOTIFICATION = "show_status_notification"
    private const val PREF_SHOULD_AUTO_START = "should_auto_start"

    val listeners = CopyOnWriteArrayList<(Event) -> kotlin.Unit>()
    @Volatile var service: MyGoVpnService? = null
    @Volatile var created = CountDownLatch(1)
    /** Preserve order when Android calls us before Go has registered its listener. */
    private val pending = ArrayDeque<Event>()
    @Volatile var status: String = ""
    /** Whether the service has an interface (its notification then says idle, not starting). */
    @Volatile var established = false
    /** Whether the foreground notification may show network names. */
    @Volatile var showNotification = true
    @Volatile private var prefLoaded = false

    fun loadNotificationPref(ctx: Context): Boolean {
        if (!prefLoaded) {
            val sp = ctx.applicationContext.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
            showNotification = sp.getBoolean(PREF_SHOW_NOTIFICATION, true)
            prefLoaded = true
        }
        return showNotification
    }

    fun saveNotificationPref(ctx: Context, show: Boolean) {
        if (loadNotificationPref(ctx) == show) return
        showNotification = show
        prefLoaded = true
        ctx.applicationContext.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
            .edit()
            .putBoolean(PREF_SHOW_NOTIFICATION, show)
            .apply()
    }

    fun rememberIntent(ctx: Context, on: Boolean) {
        val prefs = ctx.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
        if (prefs.getBoolean(PREF_SHOULD_AUTO_START, !on) == on) return
        prefs.edit().putBoolean(PREF_SHOULD_AUTO_START, on).apply()
    }

    /** Read the authoritative records as well, including upgrades from pre-flag versions. */
    fun desired(ctx: Context): Boolean {
        val state = File(ctx.filesDir, "state")
        val profiles = File(state, "profiles.json")
        if (!profiles.isFile) return false
        return runCatching {
            val file = File(state, "phone.json")
            val policy = if (file.exists()) JSONObject(file.readText()) else JSONObject()
            if (policy.has("stop_pending") && policy.get("stop_pending") != false) return false
            val entries = JSONObject(profiles.readText()).optJSONArray("profiles") ?: return false
            val ids = HashSet<String>()
            var requested = false
            for (i in 0 until entries.length()) {
                val item = entries.getJSONObject(i)
                ids.add(item.getString("id"))
                if (item.opt("run") == true) requested = true
            }
            for (key in listOf("paused", "slept", "await_consent")) {
                if (!policy.has(key) || policy.isNull(key)) continue
                val list = policy.getJSONArray(key)
                if ((0 until list.length()).any { list.getString(it) in ids }) requested = true
            }
            requested
        }.getOrDefault(false)
    }

    /** Requests one background restore after checking durable intent and existing consent. */
    fun restore(ctx: Context, action: String): Boolean {
        if (!ctx.getSystemService(UserManager::class.java).isUserUnlocked) return false
        if (service != null) return true
        val wanted = desired(ctx)
        rememberIntent(ctx, wanted)
        if (!wanted) return false
        return try {
            if (VpnService.prepare(ctx) != null) return false
            ctx.startForegroundService(Intent(ctx, MyGoVpnService::class.java).setAction(action)) != null
        } catch (e: RuntimeException) {
            Log.w(TAG, "VPN background start denied: ${e.javaClass.simpleName}")
            false
        }
    }

    @Synchronized fun subscribe(listener: (Event) -> Unit) {
        listeners.add(listener)
        while (pending.isNotEmpty()) listener(pending.removeFirst())
    }

    @Synchronized fun emit(e: Event) {
        if (listeners.isEmpty() && e.kind in listOf("start", "stop", "revoke", "nodeid")) {
            if (e.kind == "nodeid") {
                pending.removeAll { it.kind == "nodeid" }
                pending.addLast(e)
            } else if (pending.lastOrNull() != e) {
                pending.addLast(e)
            }
            return
        }
        for (l in listeners) {
            try {
                l(e)
            } catch (t: Throwable) {
                Log.w(TAG, "event ${e.kind}: $t")
            }
        }
    }
}

/** Restores consented networks after unlock. No Activity or permission dialog is launched. */
class VpnBootstrapReceiver : BroadcastReceiver() {
    override fun onReceive(ctx: Context, intent: Intent) {
        val action = when (intent.action) {
            Intent.ACTION_BOOT_COMPLETED -> MyGoVpnService.ACTION_BOOT
            Intent.ACTION_MY_PACKAGE_REPLACED -> MyGoVpnService.ACTION_REPLACED
            else -> return
        }
        VpnHub.restore(ctx, action)
    }
}

/**
 * A sticky record for the active session, in the VPN's process. On Android 16 the system's
 * unbind can detach the dead VPN before its sticky restart is scheduled. This service has
 * no binding, periodic work or separate process. Only a system restart delivers a null intent.
 */
class VpnSessionService : Service() {
    override fun onBind(intent: Intent?) = null

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        if (VpnHub.service != null) return START_STICKY
        if (intent == null && VpnHub.restore(this, MyGoVpnService.ACTION_RECOVER)) {
            return START_STICKY
        }
        stopSelf(startId)
        return START_NOT_STICKY
    }
}

private object AndroidVPN : VPN {
    private var netCallback: ConnectivityManager.NetworkCallback? = null
    private var screenReceiver: BroadcastReceiver? = null
    @Volatile private var lastWifiSSID: Pair<Network, String>? = null
    @Volatile private var lastNetSig: String = ""

    init {
        MyGoIdentityConsensus.setOnConvergedListener { newNodeId ->
            VpnHub.emit(Event("nodeid", newNodeId))
        }
    }

    override suspend fun consent(): Boolean {
        val ctx = Native.context
        val intent = VpnService.prepare(ctx) ?: return true
        return suspendCancellableCoroutine { cont ->
            Native.onMain {
                try {
                    PluginHost.startForResult(intent) { code, _ ->
                        if (cont.isActive) cont.resume(code == Activity.RESULT_OK)
                    }
                } catch (t: Throwable) {
                    if (cont.isActive) cont.resume(false)
                }
            }
        }
    }

    override fun prepared() = runCatching { VpnService.prepare(Native.context) == null }.getOrDefault(false)

    override fun setAutoStart(on: Boolean) = VpnHub.rememberIntent(Native.context, on)

    override fun startService() {
        val ctx = Native.context
        if (VpnHub.service != null) return
        check(prepared()) { "VPN consent is required" }
        val ready = CountDownLatch(1)
        VpnHub.created = ready
        if (VpnHub.service != null) return
        ctx.startForegroundService(Intent(ctx, MyGoVpnService::class.java).setAction(MyGoVpnService.ACTION_CONNECT))
        check(ready.await(10, TimeUnit.SECONDS) && VpnHub.service != null) { "VPN foreground start failed" }
    }

    override fun establish(cfg: Config): Long {
        val ctx = Native.context
        startService()
        val svc = checkNotNull(VpnHub.service)
        val b = svc.Builder().setSession(cfg.session).setMtu(cfg.mtu.toInt()).setBlocking(false)
        for (a in cfg.addresses) {
            val (ip, len) = split(a)
            runCatching { b.addAddress(ip, len) }.onFailure { Log.w(TAG, "addAddress $a: $it") }
        }
        for (r in cfg.routes) {
            val (ip, len) = split(r)
            runCatching { b.addRoute(ip, len) }.onFailure { Log.w(TAG, "addRoute $r: $it") }
        }
        for (d in cfg.dns) b.addDnsServer(d)
        for (s in cfg.search) b.addSearchDomain(s)
        if (cfg.allowed.isNotEmpty()) {
            // Android 16's Builder can accept a name with no installed UID.
            var accepted = false
            for (p in cfg.allowed.distinct()) {
                try {
                    if (ctx.packageManager.getPackageUid(p, 0) == ctx.applicationInfo.uid) continue
                    b.addAllowedApplication(p)
                    accepted = true
                } catch (_: PackageManager.NameNotFoundException) {
                    // An app may have been removed since this policy was saved.
                }
            }
            check(accepted) { "No eligible VPN applications" }
        } else {
            b.addDisallowedApplication(ctx.packageName)
            for (p in cfg.disallowed) runCatching { b.addDisallowedApplication(p) }
        }
        // Without this Android blocks the family the VPN has no route of
        // (IPv6 while only EasyTier runs): it must reach the phone's own
        // connection instead.
        b.allowFamily(OsConstants.AF_INET)
        b.allowFamily(OsConstants.AF_INET6)
        if (Build.VERSION.SDK_INT >= 29) b.setMetered(false)
        // establish() needs this app to be the prepared VPN, which only
        // prepare() makes it: after a reboot, or when the daemon, the tile
        // or Always-on starts a network without the window asking first.
        // With consent given, prepare() returns null and takes the VPN.
        val pfd = b.establish()
            ?: (if (VpnService.prepare(ctx) == null) b.establish() else null)
            ?: throw IllegalStateException("Android has not allowed this app's VPN; open the app to allow it")
        VpnHub.status = cfg.status
        VpnHub.established = true
        Log.i(TAG, "vpn established: addresses=${cfg.addresses.size} routes=${cfg.routes.size}")
        svc.notifyStatus()
        MyGoTileService.refresh(ctx)
        return pfd.detachFd().toLong()
    }

    override fun updateStatus(status: String) {
        if (VpnHub.status == status) return
        VpnHub.status = status
        VpnHub.service?.notifyStatus()
        MyGoTileService.refresh(Native.context)
    }

    override fun setStatusNotification(show: Boolean) {
        val ctx = Native.context
        VpnHub.saveNotificationPref(ctx, show)
        VpnHub.service?.applyNotificationPolicy()
    }

    override fun stop() {
        VpnHub.service?.shutdown()
    }

    override fun watch(onEvent: (Event) -> kotlin.Unit): AutoCloseable {
        VpnHub.subscribe(onEvent)
        ensureNetworkCallback()
        ensureSystemWatchers()
        // A Binder cold start can happen long after the last screen-off broadcast.
        val pm = Native.context.getSystemService(PowerManager::class.java)
        VpnHub.emit(Event("screen", if (pm.isInteractive) "on" else "off"))
        VpnHub.emit(Event("doze", if (pm.isDeviceIdleMode) "on" else "off"))
        VpnHub.emit(Event("power", if (isCharging(Native.context)) "charging" else "battery"))
        return NativeCloser {
            VpnHub.listeners.remove(onEvent)
            if (VpnHub.listeners.isEmpty()) stopWatchers()
        }
    }

    /** Reports whether the device is currently charging or connected to external power. */
    private fun isCharging(ctx: Context): Boolean {
        val bm = ctx.getSystemService(BatteryManager::class.java)
        if (bm?.isCharging == true) return true
        val sticky = runCatching {
            ctx.registerReceiver(null, IntentFilter(Intent.ACTION_BATTERY_CHANGED))
        }.getOrNull()
        val plugged = sticky?.getIntExtra(BatteryManager.EXTRA_PLUGGED, 0) ?: 0
        return plugged != 0
    }

    /** Reports changes of the phone's own connection (this app is outside its VPN, so its default network is the real one). */
    private fun ensureNetworkCallback() {
        if (netCallback != null) return
        val ctx = Native.context
        val cm = ctx.getSystemService(ConnectivityManager::class.java)
        val emitIfChanged = { reason: String ->
            val u = underlying()
            val net = cm.activeNetwork
            val sig = "${net?.networkHandle}|${u.prefixes.sorted()}|${u.connected}|${u.wiFi}|${u.metered}|${u.ssid}|${u.dns.sorted()}"
            if (sig != lastNetSig) {
                lastNetSig = sig
                VpnHub.emit(Event("network", reason))
            }
        }
        val makeCb = {
            if (Build.VERSION.SDK_INT >= 31) {
                object : ConnectivityManager.NetworkCallback(FLAG_INCLUDE_LOCATION_INFO) {
                    override fun onAvailable(network: Network) = emitIfChanged("available")
                    override fun onLinkPropertiesChanged(network: Network, lp: LinkProperties) = emitIfChanged("link")
                    override fun onLost(network: Network) {
                        if (lastWifiSSID?.first == network) lastWifiSSID = null
                        emitIfChanged("lost")
                    }
                    override fun onCapabilitiesChanged(network: Network, caps: NetworkCapabilities) {
                        val wi = caps.transportInfo as? WifiInfo
                        if (wi != null) {
                            lastWifiSSID = network to cleanSSID(wi.ssid)
                        } else if (lastWifiSSID?.first == network) {
                            lastWifiSSID = null
                        }
                        emitIfChanged("capabilities")
                    }
                }
            } else {
                object : ConnectivityManager.NetworkCallback() {
                    override fun onAvailable(network: Network) = emitIfChanged("available")
                    override fun onLinkPropertiesChanged(network: Network, lp: LinkProperties) = emitIfChanged("link")
                    override fun onLost(network: Network) {
                        lastWifiSSID = null
                        emitIfChanged("lost")
                    }
                    override fun onCapabilitiesChanged(network: Network, caps: NetworkCapabilities) =
                        emitIfChanged("capabilities")
                }
            }
        }
        val cb = makeCb()
        cm.registerDefaultNetworkCallback(cb)
        netCallback = cb
    }

    private fun ensureSystemWatchers() {
        if (screenReceiver != null) return
        val ctx = Native.context
        val recv = object : BroadcastReceiver() {
            override fun onReceive(context: Context?, intent: Intent?) {
                when (intent?.action) {
                    Intent.ACTION_PACKAGE_ADDED, Intent.ACTION_PACKAGE_REMOVED,
                    Intent.ACTION_PACKAGE_REPLACED -> MyGoIdentityConsensus.invalidateCache()
                    Intent.ACTION_SCREEN_ON -> VpnHub.emit(Event("screen", "on"))
                    Intent.ACTION_SCREEN_OFF -> VpnHub.emit(Event("screen", "off"))
                    Intent.ACTION_POWER_CONNECTED -> VpnHub.emit(Event("power", "charging"))
                    Intent.ACTION_POWER_DISCONNECTED -> VpnHub.emit(Event("power", "battery"))
                    PowerManager.ACTION_DEVICE_IDLE_MODE_CHANGED -> {
                        val pm = ctx.getSystemService(PowerManager::class.java)
                        val idle = pm?.isDeviceIdleMode == true
                        VpnHub.emit(Event("doze", if (idle) "on" else "off"))
                    }
                }
            }
        }
        val filter = IntentFilter().apply {
            addAction(Intent.ACTION_SCREEN_ON)
            addAction(Intent.ACTION_SCREEN_OFF)
            addAction(Intent.ACTION_POWER_CONNECTED)
            addAction(Intent.ACTION_POWER_DISCONNECTED)
            addAction(PowerManager.ACTION_DEVICE_IDLE_MODE_CHANGED)
        }
        if (Build.VERSION.SDK_INT >= 33) {
            ctx.registerReceiver(recv, filter, Context.RECEIVER_NOT_EXPORTED)
        } else {
            ctx.registerReceiver(recv, filter)
        }
        // Package URIs require a separate filter from screen and power events.
        val packages = IntentFilter().apply {
            addAction(Intent.ACTION_PACKAGE_ADDED)
            addAction(Intent.ACTION_PACKAGE_REMOVED)
            addAction(Intent.ACTION_PACKAGE_REPLACED)
            addDataScheme("package")
        }
        if (Build.VERSION.SDK_INT >= 33) {
            ctx.registerReceiver(recv, packages, Context.RECEIVER_NOT_EXPORTED)
        } else {
            ctx.registerReceiver(recv, packages)
        }
        screenReceiver = recv
    }

    private fun stopWatchers() {
        val ctx = Native.context
        netCallback?.let { cb ->
            runCatching { ctx.getSystemService(ConnectivityManager::class.java).unregisterNetworkCallback(cb) }
            netCallback = null
            lastWifiSSID = null
            lastNetSig = ""
        }
        screenReceiver?.let { r ->
            runCatching { ctx.unregisterReceiver(r) }
            screenReceiver = null
        }
    }

    private fun cleanSSID(raw: String?): String {
        val s = (raw ?: "").trim('"')
        return if (s == "<unknown ssid>" || s == WifiManager.UNKNOWN_SSID) "" else s
    }

    override fun underlying(): Underlying {
        val ctx = Native.context
        val cm = ctx.getSystemService(ConnectivityManager::class.java)
        val net = cm.activeNetwork ?: return Underlying(false, false, false, "")
        val caps = cm.getNetworkCapabilities(net)
        val wifi = caps?.hasTransport(NetworkCapabilities.TRANSPORT_WIFI) == true
        val metered = caps?.hasCapability(NetworkCapabilities.NET_CAPABILITY_NOT_METERED) != true
        val properties = cm.getLinkProperties(net)
        val dns = properties?.dnsServers?.mapNotNull { it.hostAddress } ?: emptyList()
        val prefixes = if (properties != null && caps?.hasTransport(NetworkCapabilities.TRANSPORT_VPN) != true) {
            properties.linkAddresses.map { it.toString() } + properties.routes.map { it.destination.toString() }
        } else emptyList()
        var ssid = ""
        if (wifi && ctx.checkSelfPermission(Manifest.permission.ACCESS_FINE_LOCATION) == PackageManager.PERMISSION_GRANTED) {
            if (Build.VERSION.SDK_INT >= 29) {
                ssid = cleanSSID((caps?.transportInfo as? WifiInfo)?.ssid)
                if (ssid.isEmpty()) ssid = lastWifiSSID?.takeIf { it.first == net }?.second.orEmpty()
            }
            if (ssid.isEmpty()) {
                @Suppress("DEPRECATION")
                ssid = cleanSSID(ctx.applicationContext.getSystemService(WifiManager::class.java)?.connectionInfo?.ssid)
            }
        }
        return Underlying(true, wifi, metered, ssid, dns, prefixes)
    }

    /** Reads this process's UID only. This never schedules polling or requests usage access. */
    override fun traffic(): TrafficTotals {
        val uid = android.os.Process.myUid()
        val elapsed = android.os.SystemClock.elapsedRealtime()
        val start = android.os.Process.getStartElapsedRealtime()
        return runCatching {
            TrafficTotals(elapsed, start, TrafficStats.getUidRxPackets(uid), TrafficStats.getUidTxPackets(uid),
                TrafficStats.getUidRxBytes(uid), TrafficStats.getUidTxBytes(uid))
        }.getOrElse { TrafficTotals(elapsed, start, -1L, -1L, -1L, -1L) }
    }

    override fun alwaysOn(): AlwaysOn {
        val svc = VpnHub.service ?: return AlwaysOn(false, false)
        return AlwaysOn(svc.isAlwaysOn, svc.isLockdownEnabled)
    }

    override fun openSettings() {
        Native.onMain {
            val a = Native.activity ?: return@onMain
            a.startActivity(Intent(Settings.ACTION_VPN_SETTINGS))
        }
    }

    override suspend fun askLocation(): Boolean = suspendCancellableCoroutine { cont ->
        Native.onMain {
            PluginHost.requestPermissions(arrayOf(Manifest.permission.ACCESS_FINE_LOCATION)) { ok ->
                if (cont.isActive) cont.resume(ok)
            }
        }
    }

    override fun locationAccess(): String {
        val ctx = Native.context
        if (ctx.checkSelfPermission(Manifest.permission.ACCESS_FINE_LOCATION) != PackageManager.PERMISSION_GRANTED) {
            return "none"
        }
        if (Build.VERSION.SDK_INT >= 29 &&
            ctx.checkSelfPermission(Manifest.permission.ACCESS_BACKGROUND_LOCATION) != PackageManager.PERMISSION_GRANTED) {
            return "foreground"
        }
        return "background"
    }

    override suspend fun askBackgroundLocation(): String {
        if (locationAccess() == "none") {
            val granted = askLocation()
            if (!granted || locationAccess() != "foreground") {
                return locationAccess()
            }
        }
        if (Build.VERSION.SDK_INT >= 29 && locationAccess() == "foreground") {
            suspendCancellableCoroutine<Boolean> { cont ->
                Native.onMain {
                    PluginHost.requestPermissions(arrayOf(Manifest.permission.ACCESS_BACKGROUND_LOCATION)) { ok ->
                        if (cont.isActive) cont.resume(ok)
                    }
                }
            }
        }
        return locationAccess()
    }

    override fun apps(): List<AppInfo> {
        val pm = Native.context.packageManager
        val main = Intent(Intent.ACTION_MAIN).addCategory(Intent.CATEGORY_LAUNCHER)
        return pm.queryIntentActivities(main, 0)
            .map { AppInfo(it.activityInfo.packageName, it.loadLabel(pm).toString()) }
            .filter { it.`package` != Native.context.packageName }
            .distinctBy { it.`package` }
            .sortedBy { it.label.lowercase() }
    }

    override fun deviceName(): String {
        val ctx = Native.context
        val name = runCatching { Settings.Global.getString(ctx.contentResolver, Settings.Global.DEVICE_NAME) }.getOrNull()
        return (name ?: Build.MODEL ?: "android").trim()
    }

    override fun watchBridge(onChannel: (BridgeChannel) -> kotlin.Unit): AutoCloseable {
        return BridgeHub.subscribe(onChannel)
    }

    override fun resolveNodeID(): String {
        return MyGoIdentityConsensus.resolve(Native.context).nodeId
    }

    override fun batteryOptimizationIgnored(): Boolean {
        val ctx = Native.context
        val pm = ctx.getSystemService(PowerManager::class.java) ?: return false
        return runCatching { pm.isIgnoringBatteryOptimizations(ctx.packageName) }.getOrDefault(false)
    }

    override fun requestIgnoreBatteryOptimizations() {
        Native.onMain {
            val ctx = Native.activity ?: Native.context
            val pkgUri = Uri.parse("package:${ctx.packageName}")
            val candidates = listOf(
                Intent(Settings.ACTION_REQUEST_IGNORE_BATTERY_OPTIMIZATIONS, pkgUri),
                Intent(Settings.ACTION_IGNORE_BATTERY_OPTIMIZATION_SETTINGS),
                Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS, pkgUri),
            )
            for (intent in candidates) {
                intent.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
                try {
                    ctx.startActivity(intent)
                    return@onMain
                } catch (t: Throwable) {
                    Log.w(TAG, "battery optimization intent ${intent.action} failed: ${t.javaClass.simpleName}")
                }
            }
        }
    }

    private fun split(s: String): Pair<String, Int> {
        val i = s.lastIndexOf('/')
        return if (i < 0) Pair(s, if (s.contains(':')) 128 else 32) else Pair(s.substring(0, i), s.substring(i + 1).toInt())
    }
}

/**
 * MyGoVpnService is the app's VPN: a foreground service whose interface the
 * daemon builds (VPN.establish). Always-on VPN and the Quick Settings tile
 * start it with no window; it then starts Go headless and tells it so.
 */
class MyGoVpnService : VpnService() {
    companion object {
        const val ACTION_CONNECT = "com.yuanzhe.easytiermygo.CONNECT"
        const val ACTION_STOP = "com.yuanzhe.easytiermygo.STOP"
        const val ACTION_START = "com.yuanzhe.easytiermygo.START"
        const val ACTION_RESTORE_NOTIFICATION = "com.yuanzhe.easytiermygo.RESTORE_NOTIFICATION"
        const val ACTION_BOOT = "com.yuanzhe.easytiermygo.BOOT"
        const val ACTION_REPLACED = "com.yuanzhe.easytiermygo.REPLACED"
        const val ACTION_RECOVER = "com.yuanzhe.easytiermygo.RECOVER"
        private const val CHANNEL = "vpn"
        private const val NOTE = 1
    }

    private val mainHandler = android.os.Handler(android.os.Looper.getMainLooper())
    private var restoreReceiver: BroadcastReceiver? = null
    @Volatile private var shuttingDown = false
    @Volatile private var inForeground = false
    private var restoreWindowStart = 0L
    private var restoreCount = 0
    private val restoreRunnable = Runnable { restoreNotificationIfNeeded() }

    override fun onCreate() {
        super.onCreate()
        VpnHub.loadNotificationPref(this)
        registerRestoreReceiver()
    }

    private fun registerRestoreReceiver() {
        if (restoreReceiver != null) return
        val recv = object : BroadcastReceiver() {
            override fun onReceive(context: Context?, intent: Intent?) {
                if (intent?.action != ACTION_RESTORE_NOTIFICATION) return
                if (shuttingDown || VpnHub.service !== this@MyGoVpnService) return
                mainHandler.removeCallbacks(restoreRunnable)
                mainHandler.postDelayed(restoreRunnable, 250L)
            }
        }
        val filter = IntentFilter(ACTION_RESTORE_NOTIFICATION)
        if (Build.VERSION.SDK_INT >= 33) {
            registerReceiver(recv, filter, Context.RECEIVER_NOT_EXPORTED)
        } else {
            registerReceiver(recv, filter)
        }
        restoreReceiver = recv
    }

    private fun restoreNotificationIfNeeded() {
        if (shuttingDown || VpnHub.service !== this) return
        val nm = getSystemService(NotificationManager::class.java)
        if (!nm.areNotificationsEnabled()) return
        val ch = nm.getNotificationChannel(CHANNEL)
        if (ch != null && ch.importance == NotificationManager.IMPORTANCE_NONE) return
        val now = android.os.SystemClock.elapsedRealtime()
        if (now - restoreWindowStart > 2000L) {
            restoreWindowStart = now
            restoreCount = 0
        }
        if (restoreCount >= 4) return
        restoreCount++
        if (foreground()) nm.notify(NOTE, notification())
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        shuttingDown = false
        if (!foreground()) {
            stopService(Intent(this, VpnSessionService::class.java))
            VpnHub.created.countDown()
            return START_NOT_STICKY
        }
        val first = VpnHub.service !== this
        VpnHub.service = this
        if (first && intent?.action != ACTION_STOP) {
            runCatching { startService(Intent(this, VpnSessionService::class.java)) }
                .onFailure { Log.w(TAG, "Session recovery unavailable: ${it.javaClass.simpleName}") }
        }
        VpnHub.created.countDown()
        if (intent?.action != ACTION_CONNECT) HostImpl.startHeadless(applicationContext)
        when (intent?.action) {
            ACTION_CONNECT -> {}
            ACTION_STOP -> VpnHub.emit(Event("stop", "notification"))
            else -> {
                // Always-on VPN (action android.net.VpnService), a restart
                // after the process died (no intent) or the tile.
                val why = when (intent?.action) {
                    ACTION_START -> "tile"
                    ACTION_BOOT -> "boot"
                    ACTION_REPLACED -> "package-replaced"
                    ACTION_RECOVER -> "process-restart"
                    else -> if (isAlwaysOn) "always-on" else "system"
                }
                VpnHub.emit(Event("start", why))
            }
        }
        return START_STICKY
    }

    override fun onRevoke() {
        VpnHub.emit(Event("revoke", "revoked"))
        shutdown()
    }

    override fun onDestroy() {
        shuttingDown = true
        inForeground = false
        mainHandler.removeCallbacks(restoreRunnable)
        restoreReceiver?.let { r ->
            runCatching { unregisterReceiver(r) }
            restoreReceiver = null
        }
        if (VpnHub.service === this) {
            stopService(Intent(this, VpnSessionService::class.java))
            VpnHub.service = null
            VpnHub.status = ""
            VpnHub.established = false
        }
        MyGoTileService.refresh(this)
        super.onDestroy()
    }

    /** Stops the foreground service; the interface goes away when Go closes its descriptor. */
    fun shutdown() {
        shuttingDown = true
        if (VpnHub.service === this) {
            VpnHub.service = null
            stopService(Intent(this, VpnSessionService::class.java))
        }
        inForeground = false
        mainHandler.removeCallbacks(restoreRunnable)
        VpnHub.status = ""
        VpnHub.established = false
        stopForeground(STOP_FOREGROUND_REMOVE)
        getSystemService(NotificationManager::class.java).cancel(NOTE)
        stopSelf()
        MyGoTileService.refresh(this)
    }

    /** Changes only notification content, retaining the foreground lifetime. */
    fun applyNotificationPolicy() {
        notifyStatus()
        MyGoTileService.refresh(this)
    }

    private fun notification(): Notification {
        val nm = getSystemService(NotificationManager::class.java)
        if (nm.getNotificationChannel(CHANNEL) == null) {
            nm.createNotificationChannel(NotificationChannel(CHANNEL, "VPN", NotificationManager.IMPORTANCE_LOW))
        }
        val open = packageManager.getLaunchIntentForPackage(packageName)?.let {
            PendingIntent.getActivity(this, 0, it, PendingIntent.FLAG_IMMUTABLE)
        }
        val stop = PendingIntent.getService(this, 1, Intent(this, MyGoVpnService::class.java).setAction(ACTION_STOP),
            PendingIntent.FLAG_IMMUTABLE)
        val restore = PendingIntent.getBroadcast(
            this, 2, Intent(ACTION_RESTORE_NOTIFICATION).setPackage(packageName),
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT
        )
        val b = Notification.Builder(this, CHANNEL)
            .setSmallIcon(R.drawable.ic_stat_mygo)
            .setContentTitle(getString(R.string.mygo_vpn_title))
            .setContentText(if (!VpnHub.showNotification) null else VpnHub.status.ifEmpty {
                getString(if (VpnHub.established) R.string.mygo_vpn_idle else R.string.mygo_vpn_starting)
            })
            .setOngoing(true)
            .setDeleteIntent(restore)
            .addAction(Notification.Action.Builder(null, getString(R.string.mygo_vpn_disconnect), stop).build())
        if (open != null) b.setContentIntent(open)
        return b.build()
    }

    private fun foreground(): Boolean {
        try {
            val n = notification()
            if (Build.VERSION.SDK_INT >= 34) {
                startForeground(NOTE, n, ServiceInfo.FOREGROUND_SERVICE_TYPE_SYSTEM_EXEMPTED)
            } else {
                startForeground(NOTE, n)
            }
            inForeground = true
            return true
        } catch (e: RuntimeException) {
            Log.w(TAG, "VPN foreground promotion denied: ${e.javaClass.simpleName}")
            shutdown()
            return false
        }
    }

    /** Shows the connected networks in the notification when enabled. */
    fun notifyStatus() {
        mainHandler.post {
            if (shuttingDown || VpnHub.service !== this) return@post
            if (!inForeground && !foreground()) return@post
            getSystemService(NotificationManager::class.java).notify(NOTE, notification())
        }
    }
}

/** MyGoTileService is the Quick Settings tile: on while the VPN runs; a tap connects or disconnects. */
class MyGoTileService : TileService() {
    companion object {
        /** The tile while Quick Settings shows it. */
        @Volatile private var listening: MyGoTileService? = null

        /** Shows the VPN's current state on the tile: at once when it is on screen, else when it next is. */
        fun refresh(ctx: Context) {
            val l = listening
            if (l != null) {
                android.os.Handler(android.os.Looper.getMainLooper()).post { l.update() }
                return
            }
            runCatching { requestListeningState(ctx, ComponentName(ctx, MyGoTileService::class.java)) }
        }
    }

    override fun onStartListening() {
        listening = this
        update()
    }

    override fun onStopListening() {
        if (listening === this) listening = null
    }

    private fun update() {
        val t = qsTile ?: return
        val on = VpnHub.service != null && VpnHub.status.isNotEmpty()
        t.state = if (on) Tile.STATE_ACTIVE else Tile.STATE_INACTIVE
        if (Build.VERSION.SDK_INT >= 29) t.subtitle = VpnHub.status.takeIf { VpnHub.showNotification && it.isNotEmpty() }
        t.updateTile()
    }

    override fun onClick() {
        if (VpnHub.service != null && VpnHub.status.isNotEmpty()) {
            startService(Intent(this, MyGoVpnService::class.java).setAction(MyGoVpnService.ACTION_STOP))
            return
        }
        if (VpnService.prepare(this) != null) {
            // Consent needs the app's window.
            val open = packageManager.getLaunchIntentForPackage(packageName) ?: return
            open.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
            if (Build.VERSION.SDK_INT >= 34) {
                startActivityAndCollapse(PendingIntent.getActivity(this, 0, open, PendingIntent.FLAG_IMMUTABLE))
            } else {
                @Suppress("DEPRECATION", "StartActivityAndCollapseDeprecated")
                startActivityAndCollapse(open)
            }
            return
        }
        runCatching { startForegroundService(Intent(this, MyGoVpnService::class.java).setAction(MyGoVpnService.ACTION_START)) }
            .onFailure { Log.w(TAG, "VPN tile start denied: ${it.javaClass.simpleName}") }
    }
}
