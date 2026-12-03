package com.gameshield;

import java.io.BufferedReader;
import java.io.File;
import java.io.FileInputStream;
import java.io.IOException;
import java.io.InputStreamReader;
import java.nio.charset.Charset;
import java.util.Properties;

/**
 * 极简配置读取：APP 工作目录下的 {@code gameshield.properties}。
 *
 * <p>存在的意义是让运维/开发<b>不用改代码、不用重新打包</b>就能换调度中心：
 *
 * <pre>
 * # gameshield.properties（与 APP 可执行文件同目录）
 * scheduler=https://shield-a.yourgame.com,https://shield-b.yourgame.com
 * sidecar=bin/shield-sidecar
 * </pre>
 *
 * <p>优先级（高 → 低）：代码里显式设置 → {@code -Dgs.*} 系统属性 →
 * 环境变量 {@code GS_*} → 本文件 → 内置默认值。
 *
 * <p>只读一次并缓存；文件不存在时全部返回 null，调用方走默认值。
 */
final class Config {

    private static final String FILE_NAME = "gameshield.properties";
    private static final Charset UTF8 = Charset.forName("UTF-8");

    private static volatile Properties cached;

    private Config() {
    }

    /** 读取配置项，不存在返回 null。 */
    static String get(String key) {
        Properties p = load();
        if (p == null) {
            return null;
        }
        String v = p.getProperty(key);
        return v == null || v.trim().length() == 0 ? null : v.trim();
    }

    /** 配置文件是否被读到（排障用）。 */
    static boolean loaded() {
        return load() != null && !load().isEmpty();
    }

    private static Properties load() {
        Properties p = cached;
        if (p != null) {
            return p;
        }
        synchronized (Config.class) {
            if (cached != null) {
                return cached;
            }
            Properties np = new Properties();
            File f = new File(FILE_NAME);
            if (f.isFile()) {
                BufferedReader r = null;
                try {
                    // 用 UTF-8 读，避免中文值被按 ISO-8859-1 解成乱码
                    r = new BufferedReader(new InputStreamReader(new FileInputStream(f), UTF8));
                    np.load(r);
                } catch (IOException ignored) {
                    // 读失败就当作没有配置，不影响启动
                } finally {
                    if (r != null) {
                        try {
                            r.close();
                        } catch (IOException ignored) {
                        }
                    }
                }
            }
            cached = np;
            return np;
        }
    }
}
