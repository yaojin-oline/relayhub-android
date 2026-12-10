-keepattributes *Annotation*, Signature, InnerClasses, EnclosingMethod
-keep class com.relayhub.android.data.model.** { *; }
-keep class com.relayhub.core.** { *; }
-keep class go.** { *; }
-keepclassmembers class * {
    @kotlinx.serialization.SerialName <fields>;
}
-dontwarn okhttp3.**
-dontwarn retrofit2.**
-dontwarn go.**
-dontwarn com.relayhub.core.**
