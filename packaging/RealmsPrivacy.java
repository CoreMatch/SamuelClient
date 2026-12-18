package dev.mcnb.samuel;

import java.lang.instrument.ClassFileTransformer;
import java.lang.instrument.Instrumentation;
import java.nio.charset.StandardCharsets;
import java.security.ProtectionDomain;

/**
 * Realms accepts Microsoft credentials only. Keep the Armorial session out of
 * its background availability check and the resulting token-bearing error.
 * Change the Realms DNS suffix in memory only. Both names have the same
 * encoded size, so neither constant pool lengths nor class offsets change.
 */
public final class RealmsPrivacy implements ClassFileTransformer {
    private static final byte[] REALMS = "realms.minecraft.net".getBytes(StandardCharsets.US_ASCII);
    private static final byte[] DISABLED = "no-minecraft.invalid".getBytes(StandardCharsets.US_ASCII);

    public static void premain(String options, Instrumentation instrumentation) {
        instrumentation.addTransformer(new RealmsPrivacy());
    }

    public byte[] transform(ClassLoader loader, String name, Class<?> original,
                            ProtectionDomain domain, byte[] bytes) {
        if (loader == null || name == null || name.startsWith("dev/mcnb/samuel/")) return null;
        byte[] result = null;
        search: for (int i = 0; i <= bytes.length - REALMS.length; i++) {
            if (bytes[i] != REALMS[0]) continue;
            for (int j = 1; j < REALMS.length; j++) {
                if (bytes[i+j] != REALMS[j]) continue search;
            }
            if (result == null) result = bytes.clone();
            System.arraycopy(DISABLED, 0, result, i, DISABLED.length);
            i += REALMS.length - 1;
        }
        return result;
    }
}
