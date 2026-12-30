plugins {
	id("com.android.application")
	id("org.jetbrains.kotlin.android")
}
android {
	namespace = "ninja.nwgat.directstreamer"
	compileSdk = 36

	buildFeatures {
		buildConfig = true
	}

	defaultConfig {
		applicationId = "ninja.nwgat.directstreamer"
		minSdk = 26
		targetSdk = 36
		versionCode = 1
		versionName = "1.0"

		val backendIp = System.getenv("BACKEND_IP") ?: "127.0.0.1"
		val backendPort = System.getenv("BACKEND_PORT") ?: "8282"
		
		buildConfigField("String", "BACKEND_URL", "\"http://${backendIp}:${backendPort}\"")

		ndk {
			abiFilters += listOf("arm64-v8a", "armeabi-v7a")
		}
	}

	signingConfigs {
		val keystorePath = System.getenv("KEYSTORE_FILE")?.takeIf { it.isNotEmpty() }
			?: "../../ds-store/signing.keystore"
		val keystoreFile = file(keystorePath)
		if (keystoreFile.exists()) {
			create("persistent") {
				storeFile = keystoreFile
				storePassword = System.getenv("KEYSTORE_PASSWORD")?.takeIf { it.isNotEmpty() } ?: "directstreamer"
				keyAlias = System.getenv("KEY_ALIAS")?.takeIf { it.isNotEmpty() } ?: "directstreamer"
				keyPassword = System.getenv("KEY_PASSWORD")?.takeIf { it.isNotEmpty() } ?: storePassword
			}
		}
	}

	buildTypes {
		val activeSigningConfig = signingConfigs.findByName("persistent")
			?: signingConfigs.getByName("debug")

		debug {
			signingConfig = activeSigningConfig
		}
		release {
			isMinifyEnabled = true
			isShrinkResources = true

			proguardFiles(getDefaultProguardFile("proguard-android-optimize.txt"), "proguard-rules.pro")
			signingConfig = activeSigningConfig
		}
	}
	compileOptions {
		sourceCompatibility = JavaVersion.VERSION_1_8
		targetCompatibility = JavaVersion.VERSION_1_8
	}
	kotlinOptions {
		jvmTarget = "1.8"
	}
}
dependencies {
	implementation("androidx.core:core-ktx:1.12.0")
	implementation("androidx.appcompat:appcompat:1.6.1")
	implementation("androidx.recyclerview:recyclerview:1.3.2")
	val media3Version = "1.5.1"
	implementation("androidx.media3:media3-exoplayer:$media3Version")
	implementation("androidx.media3:media3-exoplayer-dash:$media3Version")
	implementation("androidx.media3:media3-datasource-okhttp:$media3Version")
	implementation("androidx.media3:media3-ui:$media3Version")
	
	implementation("com.squareup.okhttp3:okhttp:4.12.0")
	implementation("org.jetbrains.kotlinx:kotlinx-coroutines-android:1.7.3")
	implementation("androidx.lifecycle:lifecycle-runtime-ktx:2.6.2")
}
