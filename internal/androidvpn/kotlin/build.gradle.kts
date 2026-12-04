// The Kotlin of the native module androidvpn: an Android library, which mygo
// build adds to the app's Gradle build. It carries EasyTier's library
// (libeasytier_ffi.so, built from the pinned tag; see doc/en-us/android.md)
// in src/main/jniLibs/<abi>/, which is not committed.
plugins {
    id("com.android.library")
    id("org.jetbrains.kotlin.android")
}

android {
    namespace = "com.github.yuanzhe_99.easytier_mygo.internal.androidvpn"
    packaging { jniLibs { useLegacyPackaging = false } }
    defaultConfig {
        // Keep only the ABIs Go was built for (android/arm64 or android/amd64).
        providers.gradleProperty("mygoAbis").orNull?.split(',')?.filter { it.isNotEmpty() }?.let { abis ->
            ndk.abiFilters.addAll(abis)
        }
    }
    sourceSets {
        getByName("main") {
            jniLibs.setSrcDirs(emptyList<File>())
        }
    }
}

// Stage only the requested ABIs, so an arm64 APK never carries another's library.
val stageJniLibs = tasks.register<Sync>("stageEasyTierJniLibs") {
    val abis = providers.gradleProperty("mygoAbis").orNull?.split(',')?.filter { it.isNotEmpty() }
    from("src/main/jniLibs") {
        if (!abis.isNullOrEmpty()) {
            abis.forEach { include("$it/**") }
        }
    }
    into(layout.buildDirectory.dir("stagedJniLibs"))
}

android.sourceSets.getByName("main").jniLibs.srcDir(stageJniLibs.map { it.destinationDir })

tasks.matching { it.name.contains("JniLibFolders") }.configureEach {
    dependsOn(stageJniLibs)
}

dependencies {
}
