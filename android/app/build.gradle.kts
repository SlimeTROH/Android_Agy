import org.jetbrains.kotlin.gradle.dsl.JvmTarget
import java.util.Properties

plugins {
    id("com.android.application")
    id("org.jetbrains.kotlin.android")
    id("org.jetbrains.kotlin.plugin.compose")
    id("org.jetbrains.kotlin.plugin.serialization")
}

val signingFile = rootProject.file("keystore/signing.properties")
val releaseKeystore = rootProject.file("keystore/androidagy-release.p12")
val releaseSigning = Properties().apply {
    if (signingFile.isFile) signingFile.inputStream().use { load(it) }
}
val signedRelease = signingFile.isFile && releaseKeystore.isFile

android {
    namespace = "com.androidagy.app"
    compileSdk = 35
    buildToolsVersion = "35.0.0"

    defaultConfig {
        applicationId = "com.androidagy.app"
        minSdk = 26
        targetSdk = 35
        versionCode = 16
        versionName = "1.0.0"
        resValue("string", "app_name", "AndroidAgy")
    }

    signingConfigs {
        if (signedRelease) create("localRelease") {
            storeFile = releaseKeystore
            storeType = "PKCS12"
            storePassword = releaseSigning.getProperty("storePassword")
            keyAlias = "androidagy"
            keyPassword = releaseSigning.getProperty("storePassword")
        }
    }

    buildTypes {
        debug {
            applicationIdSuffix = ".debug"
            versionNameSuffix = "-debug"
            resValue("string", "app_name", "AndroidAgy 调试")
        }
        release {
            if (signedRelease) signingConfig = signingConfigs.getByName("localRelease")
            isMinifyEnabled = true
            isShrinkResources = true
            proguardFiles(getDefaultProguardFile("proguard-android-optimize.txt"), "proguard-rules.pro")
        }
    }

    buildFeatures { compose = true }
    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }
}

kotlin { compilerOptions { jvmTarget.set(JvmTarget.JVM_17) } }

tasks.matching { it.name == "packageRelease" }.configureEach {
    doFirst { check(signedRelease) { "Run scripts/build-android.ps1 to create local release signing credentials." } }
}

val liveBridgeTest = providers.environmentVariable("ANDROIDAGY_LIVE_BRIDGE")
tasks.withType<Test>().configureEach {
    // The build's download proxy can require TLS 1.2. Local TLS fixtures test 1.3.
    systemProperty("jdk.tls.client.protocols", "TLSv1.3,TLSv1.2")
    outputs.upToDateWhen { !liveBridgeTest.isPresent }
    outputs.doNotCacheIf("The live bridge test depends on the current PC engines") { liveBridgeTest.isPresent }
}

dependencies {
    implementation(platform("androidx.compose:compose-bom:2025.05.01"))
    implementation("androidx.compose.ui:ui")
    implementation("androidx.compose.foundation:foundation")
    implementation("androidx.compose.material3:material3")
    implementation("androidx.compose.material:material-icons-extended")
    implementation("androidx.activity:activity-compose:1.10.1")
    implementation("androidx.navigation:navigation-compose:2.9.0")
    implementation("androidx.lifecycle:lifecycle-runtime-compose:2.9.0")
    implementation("androidx.core:core-ktx:1.16.0")
    implementation("org.jetbrains.kotlinx:kotlinx-coroutines-android:1.10.2")
    implementation("org.jetbrains.kotlinx:kotlinx-serialization-json:1.8.1")
    implementation("com.squareup.okhttp3:okhttp:4.12.0")
    implementation("org.commonmark:commonmark:0.24.0")

    val cameraVersion = "1.4.2"
    implementation("androidx.camera:camera-core:$cameraVersion")
    implementation("androidx.camera:camera-camera2:$cameraVersion")
    implementation("androidx.camera:camera-lifecycle:$cameraVersion")
    implementation("androidx.camera:camera-view:$cameraVersion")
    implementation("com.google.zxing:core:3.5.3")

    testImplementation("junit:junit:4.13.2")
    testImplementation("org.jetbrains.kotlinx:kotlinx-coroutines-test:1.10.2")
}
