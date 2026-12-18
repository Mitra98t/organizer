import java.util.Properties
import org.jetbrains.kotlin.gradle.dsl.JvmTarget

plugins {
    id("com.android.application")
    id("org.jetbrains.kotlin.android")
    id("rust")
}

val tauriProperties = Properties().apply {
    val propFile = file("tauri.properties")
    if (propFile.exists()) {
        propFile.inputStream().use { load(it) }
    }
}

// The key that signs the release APK. Updates install over the app only when signed by the same key, so every
// release must use the same one. Given by the environment (the release workflow) or by Gradle properties
// (~/.gradle/gradle.properties, or -P): ORGANIZER_KEYSTORE (path), ORGANIZER_KEYSTORE_PASSWORD, ORGANIZER_KEY_ALIAS,
// ORGANIZER_KEY_PASSWORD (default: the keystore's password). Without them the release APK is signed with the debug
// key of this computer (~/.android/debug.keystore), as the owner chose for now (docs/design/UPDATES.md). Moving to
// a release key later is only a change of these values, but every phone must uninstall the app once (Android
// refuses an update signed by another key).
fun signingValue(name: String): String? =
    System.getenv(name)?.takeIf { it.isNotBlank() } ?: (project.findProperty(name) as String?)?.takeIf { it.isNotBlank() }

android {
    signingConfigs {
        val store = signingValue("ORGANIZER_KEYSTORE")
        if (store != null) {
            create("release") {
                storeFile = file(store)
                storePassword = signingValue("ORGANIZER_KEYSTORE_PASSWORD")
                keyAlias = signingValue("ORGANIZER_KEY_ALIAS")
                keyPassword = signingValue("ORGANIZER_KEY_PASSWORD") ?: signingValue("ORGANIZER_KEYSTORE_PASSWORD")
            }
        }
    }
    compileSdk = 36
    namespace = "io.github.mitra98t.organizer"
    defaultConfig {
        // http:// too, also in release: the app opens the server the person chooses, often on the local network
        // (http://192.168.1.20:8080); the desktop app accepts it as well.
        manifestPlaceholders["usesCleartextTraffic"] = "true"
        applicationId = "io.github.mitra98t.organizer"
        minSdk = 24
        targetSdk = 36
        versionCode = tauriProperties.getProperty("tauri.android.versionCode", "1").toInt()
        versionName = tauriProperties.getProperty("tauri.android.versionName", "1.0")
    }
    buildTypes {
        getByName("debug") {
            manifestPlaceholders["usesCleartextTraffic"] = "true"
            isDebuggable = true
            isJniDebuggable = true
            isMinifyEnabled = false
            packaging {
                jniLibs.keepDebugSymbols.add("*/arm64-v8a/*.so")
                jniLibs.keepDebugSymbols.add("*/armeabi-v7a/*.so")
                jniLibs.keepDebugSymbols.add("*/x86/*.so")
                jniLibs.keepDebugSymbols.add("*/x86_64/*.so")
            }
        }
        getByName("release") {
            signingConfig = signingConfigs.findByName("release") ?: signingConfigs.getByName("debug")
            optimization {
               enable = true
            }
            proguardFiles(
                *fileTree(".") {
                  include("**/*.pro")
                  exclude("build/**")
                }.files.toTypedArray()
            )
        }
    }
    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_1_8
        targetCompatibility = JavaVersion.VERSION_1_8
    }
    buildFeatures {
        buildConfig = true
    }
}

kotlin {
    compilerOptions {
        jvmTarget = JvmTarget.JVM_1_8
    }
}

rust {
    rootDirRel = "../../../"
}

dependencies {
    implementation("androidx.webkit:webkit:1.14.0")
    implementation("androidx.appcompat:appcompat:1.7.1")
    implementation("androidx.activity:activity-ktx:1.10.1")
    implementation("com.google.android.material:material:1.12.0")
    implementation("androidx.lifecycle:lifecycle-process:2.10.0")
    testImplementation("junit:junit:4.13.2")
    androidTestImplementation("androidx.test.ext:junit:1.1.4")
    androidTestImplementation("androidx.test.espresso:espresso-core:3.5.0")
}

apply(from = file("tauri.build.gradle.kts"))
