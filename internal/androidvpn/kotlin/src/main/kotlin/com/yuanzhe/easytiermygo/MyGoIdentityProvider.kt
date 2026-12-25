package com.yuanzhe.easytiermygo

import android.content.ContentProvider
import android.content.ContentValues
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.database.Cursor
import android.net.Uri
import android.os.Binder
import android.os.Build
import android.os.Bundle
import android.os.SystemClock
import android.provider.Settings
import org.json.JSONObject
import java.io.File
import javax.crypto.Mac
import javax.crypto.spec.SecretKeySpec

/**
 * Exported ContentProvider (${applicationId}.mygo.netid) exposing this
 * device's NodeID consensus record strictly to verified official MyGo
 * sibling APKs and participating in bidirectional Earliest-Timestamp-Wins
 * convergence.
 */
class MyGoIdentityProvider : ContentProvider() {
    override fun onCreate(): Boolean = true

    override fun query(
        uri: Uri,
        projection: Array<out String>?,
        selection: String?,
        selectionArgs: Array<out String>?,
        sortOrder: String?,
    ): Cursor? = null

    override fun getType(uri: Uri): String? = null
    override fun insert(uri: Uri, values: ContentValues?): Uri? = null
    override fun delete(uri: Uri, selection: String?, selectionArgs: Array<out String>?): Int = 0
    override fun update(
        uri: Uri,
        values: ContentValues?,
        selection: String?,
        selectionArgs: Array<out String>?,
    ): Int = 0

    override fun call(method: String, arg: String?, extras: Bundle?): Bundle {
        val ctx = context ?: throw SecurityException("MyGoIdentityProvider missing context")
        val callingUid = Binder.getCallingUid()
        val callerPkg = MyGoCertAllowlist.verifyCallingUid(ctx, callingUid)
            ?: throw SecurityException("MyGoIdentityProvider rejects unauthorized caller UID $callingUid")
        val out = Bundle()
        if (method == MyGoIdentityConsensus.METHOD_GET_NODE_ID) {
            val token = Binder.clearCallingIdentity()
            val rec = try {
                MyGoIdentityConsensus.handleIncomingCall(ctx, callerPkg, extras)
            } finally {
                Binder.restoreCallingIdentity(token)
            }
            if (rec != null) {
                out.putString("node_id", rec.nodeId)
                out.putLong("created_at_ms", rec.createdAtMs)
                out.putString("package", ctx.packageName)
            }
        }
        return out
    }
}

/**
 * Decentralized bidirectional Earliest-Timestamp-Wins NodeID consensus across
 * official MyGo sibling APKs discovered via both ACTION_IDENTITY_PROVIDER and
 * exported installed *.mygo.netid provider authorities, bound to this app's
 * own Settings.Secure.ANDROID_ID so cross-phone backup restores automatically
 * invalidate stale cached records.
 */
object MyGoIdentityConsensus {
    const val ACTION_IDENTITY_PROVIDER = "com.yuanzhe.mygo.action.IDENTITY_PROVIDER"
    const val AUTHORITY_SUFFIX = ".mygo.netid"
    const val METHOD_GET_NODE_ID = "get_node_id"
    const val EXTRA_CALLER_NODE_ID = "caller_node_id"
    const val EXTRA_CALLER_CREATED_AT_MS = "caller_created_at_ms"
    const val FILE_NAME = "mygo_node_id.json"
    const val MIN_RECONCILE_INTERVAL_MS = 10L * 60L * 1000L
    private const val DOMAIN_SEPARATOR = "mygo/node-id/v1"
    private const val MAX_FUTURE_SKEW_MS = 5L * 60L * 1000L

    data class Record(
        val nodeId: String,
        val selfAndroidId: String,
        val createdAtMs: Long,
        val sourcePackage: String,
    )

    private val lock = Any()
    private var cachedRecord: Record? = null
    private var hasReconciled: Boolean = false
    private var lastReconcileElapsedMs: Long = 0L
    @Volatile private var lastObservedNodeId: String = ""
    @Volatile var onConverged: ((String) -> Unit)? = null

    /** Clears the in-memory consensus cache and reconciliation cooldown. */
    fun invalidateCache() {
        synchronized(lock) {
            cachedRecord = null
            hasReconciled = false
            lastReconcileElapsedMs = 0L
        }
    }

    /** Registers or clears the callback invoked when consensus converges to a different NodeID. */
    fun setOnConvergedListener(listener: ((String) -> Unit)?) {
        onConverged = listener
    }

    private fun fireConverged(newNodeId: String) {
        val l = onConverged ?: return
        try {
            l(newNodeId)
        } catch (_: Throwable) {
        }
    }

    /** Reads this device's Settings.Secure.ANDROID_ID normalized to lowercase. */
    fun selfAndroidId(context: Context): String {
        return Settings.Secure.getString(context.contentResolver, Settings.Secure.ANDROID_ID)
            ?.trim()
            ?.lowercase()
            .orEmpty()
    }

    /** Returns the cached local Record only if it matches the current device's ANDROID_ID. */
    fun readLocalValid(context: Context): Record? {
        val aid = selfAndroidId(context)
        if (aid.isEmpty()) return null
        return synchronized(lock) {
            val cached = cachedRecord
            if (cached != null && cached.selfAndroidId == aid) {
                return@synchronized cached
            }
            readLocalValidLocked(context, aid)?.also { cachedRecord = it }
        }
    }

    private fun readLocalValidLocked(context: Context, aid: String): Record? {
        val file = File(context.filesDir, FILE_NAME)
        if (!file.isFile) return null
        return try {
            val obj = JSONObject(file.readText(Charsets.UTF_8))
            val nodeId = obj.optString("node_id", "").trim().lowercase()
            val storedAid = obj.optString("self_android_id", "").trim().lowercase()
            val createdAt = obj.optLong("created_at_ms", 0L)
            val srcPkg = obj.optString("source_package", context.packageName)
            if (storedAid == aid && isValidNodeIdHex(nodeId) && createdAt > 0L) {
                Record(nodeId, aid, createdAt, srcPkg)
            } else {
                null
            }
        } catch (_: Throwable) {
            null
        }
    }

    /**
     * Handles an authenticated sibling ContentProvider.call(METHOD_GET_NODE_ID):
     * loads or derives this app's local record, compares against any valid
     * caller_node_id / caller_created_at_ms extras (with clock-skew guard),
     * atomically adopts an earlier caller record bound to THIS app's own
     * selfAndroidId(context), notifies onConverged when NodeID changes, and
     * returns the winning Record.
     */
    fun handleIncomingCall(context: Context, callerPackage: String, extras: Bundle?): Record? {
        var notifyNew: String? = null
        val result = synchronized(lock) {
            val aid = selfAndroidId(context)
            if (aid.isEmpty()) return null
            val now = System.currentTimeMillis()
            val initialLocal = readLocalValidLocked(context, aid)
            val prevNodeId = lastObservedNodeId.ifEmpty { initialLocal?.nodeId.orEmpty() }

            var best = initialLocal ?: Record(
                nodeId = deriveAndroidNodeId(aid),
                selfAndroidId = aid,
                createdAtMs = now,
                sourcePackage = context.packageName,
            )
            var needPersist = initialLocal == null

            if (extras != null) {
                val callerNodeId = extras.getString(EXTRA_CALLER_NODE_ID)?.trim()?.lowercase().orEmpty()
                val callerCreatedAt = extras.getLong(EXTRA_CALLER_CREATED_AT_MS, 0L)
                if (isValidNodeIdHex(callerNodeId) && isSaneTimestamp(callerCreatedAt, now)) {
                    // Always bind selfAndroidId to THIS app's own ANDROID_ID (never the caller's).
                    val callerRec = Record(
                        nodeId = callerNodeId,
                        selfAndroidId = aid,
                        createdAtMs = callerCreatedAt,
                        sourcePackage = callerPackage,
                    )
                    if (isEarlier(callerRec, best)) {
                        best = callerRec
                        needPersist = true
                    }
                }
            }

            if (needPersist) {
                persistAtomic(context, best)
            }
            if (prevNodeId.isNotEmpty() && prevNodeId != best.nodeId) {
                notifyNew = best.nodeId
            }
            cachedRecord = best
            lastObservedNodeId = best.nodeId
            best
        }
        notifyNew?.let { fireConverged(it) }
        return result
    }

    /**
     * Resolves and persists this device's canonical 16-hex NodeID via
     * bidirectional Earliest-Timestamp-Wins consensus across local state and
     * dynamically discovered verified sibling providers.
     *
     * To avoid repeated PackageManager and ContentResolver work across Binder
     * calls or rapid Activity transitions, successful reconciliations are cached
     * in memory for MIN_RECONCILE_INTERVAL_MS (10 minutes) unless force=true or
     * ANDROID_ID changes.
     *
     * Cross-process ContentProvider IPC runs strictly outside synchronized(lock)
     * so simultaneous resolve() calls between two sibling apps can never form
     * an AB-BA Binder deadlock.
     */
    @JvmOverloads
    fun resolve(context: Context, force: Boolean = false): Record {
        val aid = selfAndroidId(context)
        require(aid.isNotEmpty()) { "ANDROID_ID unavailable" }
        val now = System.currentTimeMillis()

        val initialLocal = synchronized(lock) {
            val cached = cachedRecord
            if (!force && hasReconciled && cached != null && cached.selfAndroidId == aid) {
                val elapsed = SystemClock.elapsedRealtime() - lastReconcileElapsedMs
                if (elapsed in 0L until MIN_RECONCILE_INTERVAL_MS) {
                    return cached
                }
            }
            readLocalValidLocked(context, aid)
        }
        var best: Record? = initialLocal
        val peersSeen = ArrayList<Triple<String, String, Record>>()

        for ((pkg, authority) in discoverSiblingProviders(context)) {
            if (pkg == context.packageName) continue
            if (!MyGoCertAllowlist.verifyPackage(context, pkg)) continue
            val peer = querySibling(context, pkg, authority, aid, best, now) ?: continue
            peersSeen.add(Triple(pkg, authority, peer))
            if (isEarlier(peer, best)) {
                best = peer
            }
        }

        if (best == null) {
            best = Record(
                nodeId = deriveAndroidNodeId(aid),
                selfAndroidId = aid,
                createdAtMs = now,
                sourcePackage = context.packageName,
            )
        }

        var notifyNew: String? = null
        val winner = synchronized(lock) {
            val currentLocal = readLocalValidLocked(context, aid)
            val prevNodeId = lastObservedNodeId.ifEmpty {
                currentLocal?.nodeId ?: initialLocal?.nodeId.orEmpty()
            }
            val finalBest = if (currentLocal != null && isEarlier(currentLocal, best)) {
                currentLocal
            } else {
                best
            }
            val changedFromDisk = currentLocal == null ||
                currentLocal.nodeId != finalBest.nodeId ||
                currentLocal.createdAtMs != finalBest.createdAtMs ||
                currentLocal.sourcePackage != finalBest.sourcePackage
            if (changedFromDisk) {
                persistAtomic(context, finalBest)
            }
            if (prevNodeId.isNotEmpty() && prevNodeId != finalBest.nodeId) {
                notifyNew = finalBest.nodeId
            }
            cachedRecord = finalBest
            hasReconciled = true
            lastReconcileElapsedMs = SystemClock.elapsedRealtime()
            lastObservedNodeId = finalBest.nodeId
            finalBest
        }

        // Propagate an earlier winning record back to any sibling that reported
        // a strictly later record (lock-free IPC).
        for ((pkg, authority, peerRec) in peersSeen) {
            if (isEarlier(winner, peerRec)) {
                querySibling(context, pkg, authority, aid, winner, now)
            }
        }

        notifyNew?.let { fireConverged(it) }
        return winner
    }

    /**
     * Dual sibling discovery combining ACTION_IDENTITY_PROVIDER intent lookup
     * with exported installed package provider scanning (*.mygo.netid) so OEM
     * ROMs that do not index <intent-filter> on <provider> still discover all
     * sibling apps.
     */
    private fun discoverSiblingProviders(context: Context): List<Pair<String, String>> {
        val pm = context.packageManager
        val seen = HashSet<String>()
        val out = ArrayList<Pair<String, String>>()

        fun addCandidate(pkg: String?, rawAuthority: String?) {
            val cleanPkg = pkg?.trim().orEmpty()
            if (cleanPkg.isEmpty()) return
            val authorities = rawAuthority
                ?.split(';')
                ?.map { it.trim() }
                ?.filter { it.isNotEmpty() }
                .orEmpty()
            val selected = authorities.filter { it.endsWith(AUTHORITY_SUFFIX) }
            val targets = if (selected.isNotEmpty()) {
                selected
            } else if (authorities.isNotEmpty()) {
                listOf(authorities.first())
            } else {
                listOf(cleanPkg + AUTHORITY_SUFFIX)
            }
            for (auth in targets) {
                if (seen.add("$cleanPkg|$auth")) {
                    out.add(cleanPkg to auth)
                }
            }
        }

        // 1. Intent-filter query for ACTION_IDENTITY_PROVIDER.
        val intent = Intent(ACTION_IDENTITY_PROVIDER)
        val resolved = runCatching {
            if (Build.VERSION.SDK_INT >= 33) {
                pm.queryIntentContentProviders(intent, PackageManager.ResolveInfoFlags.of(0L))
            } else {
                @Suppress("DEPRECATION")
                pm.queryIntentContentProviders(intent, 0)
            }
        }.getOrDefault(emptyList())

        for (ri in resolved) {
            val pi = ri.providerInfo ?: continue
            if (!pi.exported) continue
            addCandidate(pi.packageName, pi.authority)
        }

        // 2. Fallback exported provider authority scan across visible installed packages.
        val packages = runCatching {
            if (Build.VERSION.SDK_INT >= 33) {
                pm.getInstalledPackages(PackageManager.PackageInfoFlags.of(PackageManager.GET_PROVIDERS.toLong()))
            } else {
                @Suppress("DEPRECATION")
                pm.getInstalledPackages(PackageManager.GET_PROVIDERS)
            }
        }.getOrDefault(emptyList())

        for (pkgInfo in packages) {
            val providers = pkgInfo.providers ?: continue
            for (pi in providers) {
                if (!pi.exported) continue
                val rawAuth = pi.authority ?: continue
                for (auth in rawAuth.split(';')) {
                    val trimmed = auth.trim()
                    if (trimmed.endsWith(AUTHORITY_SUFFIX)) {
                        val pkg = (pi.packageName ?: pkgInfo.packageName).orEmpty()
                        if (pkg.isNotEmpty() && seen.add("$pkg|$trimmed")) {
                            out.add(pkg to trimmed)
                        }
                    }
                }
            }
        }

        return out
    }

    private fun querySibling(
        context: Context,
        pkg: String,
        authority: String,
        selfAid: String,
        localOffer: Record?,
        nowMs: Long,
    ): Record? {
        return try {
            val uri = Uri.parse("content://$authority")
            val extras = if (localOffer != null && isValidNodeIdHex(localOffer.nodeId) && isSaneTimestamp(localOffer.createdAtMs, nowMs)) {
                Bundle().apply {
                    putString(EXTRA_CALLER_NODE_ID, localOffer.nodeId)
                    putLong(EXTRA_CALLER_CREATED_AT_MS, localOffer.createdAtMs)
                }
            } else {
                null
            }
            val reply = context.contentResolver.call(uri, METHOD_GET_NODE_ID, null, extras) ?: return null
            val nodeId = reply.getString("node_id")?.trim()?.lowercase().orEmpty()
            val createdAt = reply.getLong("created_at_ms", 0L)
            if (!isValidNodeIdHex(nodeId) || !isSaneTimestamp(createdAt, nowMs)) return null
            Record(nodeId, selfAid, createdAt, pkg)
        } catch (_: Throwable) {
            null
        }
    }

    private fun isSaneTimestamp(tsMs: Long, nowMs: Long): Boolean {
        return tsMs > 0L && tsMs <= nowMs + MAX_FUTURE_SKEW_MS
    }

    private fun isEarlier(cand: Record, current: Record?): Boolean {
        if (current == null) return true
        if (cand.createdAtMs != current.createdAtMs) return cand.createdAtMs < current.createdAtMs
        return cand.nodeId < current.nodeId
    }

    private fun deriveAndroidNodeId(selfAid: String): String {
        val mac = Mac.getInstance("HmacSHA256")
        mac.init(SecretKeySpec(DOMAIN_SEPARATOR.toByteArray(Charsets.UTF_8), "HmacSHA256"))
        val digest = mac.doFinal("android\u0000$selfAid".toByteArray(Charsets.UTF_8))
        val out = digest.copyOfRange(0, 8)
        if (out.all { it == 0.toByte() }) {
            out[7] = 1
        }
        return out.joinToString("") { "%02x".format(it) }
    }

    private fun persistAtomic(context: Context, rec: Record) {
        val target = File(context.filesDir, FILE_NAME)
        val tmp = File(context.filesDir, ".$FILE_NAME.tmp")
        val json = JSONObject()
            .put("node_id", rec.nodeId)
            .put("self_android_id", rec.selfAndroidId)
            .put("created_at_ms", rec.createdAtMs)
            .put("source_package", rec.sourcePackage)
            .toString(2) + "\n"
        tmp.writeText(json, Charsets.UTF_8)
        if (!tmp.renameTo(target)) {
            target.writeText(json, Charsets.UTF_8)
            tmp.delete()
        }
    }

    private fun isValidNodeIdHex(s: String): Boolean {
        if (s.length != 16 || s == "0000000000000000") return false
        for (ch in s) {
            val ok = (ch in '0'..'9') || (ch in 'a'..'f')
            if (!ok) return false
        }
        return true
    }
}
