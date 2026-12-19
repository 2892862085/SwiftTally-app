# EasyCaptcha renderer

SwiftTally bundles the unmodified [EasyCaptcha 1.6.2](https://github.com/ele-admin/EasyCaptcha) library by 王帆 under the [Apache License 2.0](LICENSE-EasyCaptcha.txt).

- [Maven Central artifact](https://repo.maven.apache.org/maven2/com/github/whvcse/easy-captcha/1.6.2/easy-captcha-1.6.2.jar)
- SHA-256 `43f722ae4fcea59480769146a87e25a543edf952b72b3a74dec57eac89f8376a`

The Go build embeds the jar and the Java source. The API starts the renderer on demand using [JDK 11 or newer](https://docs.oracle.com/en/java/javase/11/tools/java.html) with java.desktop, font support and the java command on PATH. Chinese mode needs a font covering simplified Chinese, such as Noto Sans CJK SC. No servlet, network listener or Maven installation is needed.

The local Arithmetic subclass replaces the script engine calculation in the published jar with two-operand integer arithmetic. All images use EasyCaptcha rendering. The bridge writes a private answer and PNG to its parent over a pipe. Do not redirect the bridge output to logs.
