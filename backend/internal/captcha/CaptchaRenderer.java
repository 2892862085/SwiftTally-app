import com.wf.captcha.ArithmeticCaptcha;
import com.wf.captcha.ChineseCaptcha;
import com.wf.captcha.SpecCaptcha;
import com.wf.captcha.base.Captcha;
import java.awt.Font;
import java.awt.GraphicsEnvironment;
import java.io.*;
import java.nio.charset.StandardCharsets;
import java.security.SecureRandom;
import java.util.Base64;

// Private stdin/stdout bridge to EasyCaptcha. Only the Go API owns these pipes.
public final class CaptchaRenderer {
    private static final int WIDTH = 320, HEIGHT = 108;
    private static final SecureRandom RANDOM = new SecureRandom();

    // The 1.6.2 jar expects Nashorn. Keep its renderer and calculate two digits
    // directly so recent JDKs work and mobile users never need a minus key.
    private static final class Arithmetic extends ArithmeticCaptcha {
        Arithmetic() { super(WIDTH, HEIGHT, 2); }

        @Override protected char[] alphas() {
            int a = RANDOM.nextInt(9) + 1, b = RANDOM.nextInt(9) + 1;
            String op;
            int answer;
            switch (RANDOM.nextInt(3)) {
                case 0: op = "+"; answer = a + b; break;
                case 1:
                    if (a < b) { int swap = a; a = b; b = swap; }
                    op = "-"; answer = a - b; break;
                default: op = "x"; answer = a * b;
            }
            setArithmeticString(a + op + b + "=?");
            chars = Integer.toString(answer);
            return chars.toCharArray();
        }
    }

    private static Font chineseFont(String text) {
        Font font = new Font("Dialog", Font.BOLD, 61);
        if (font.canDisplayUpTo(text) < 0) return font;
        for (Font f : GraphicsEnvironment.getLocalGraphicsEnvironment().getAllFonts()) {
            if (f.canDisplayUpTo(text) < 0) return f.deriveFont(Font.BOLD, 61f);
        }
        return null;
    }

    private static String render(String mode) throws IOException {
        Captcha captcha;
        switch (mode) {
            case "normal": captcha = new SpecCaptcha(WIDTH, HEIGHT, 4); break;
            case "arithmetic": captcha = new Arithmetic(); break;
            case "chinese": captcha = new ChineseCaptcha(WIDTH, HEIGHT, 3); break;
            default: return "ERROR";
        }
        String answer = captcha.text();
        Font font = mode.equals("chinese") ? chineseFont(answer) : new Font("SansSerif", Font.BOLD, 64);
        if (font == null) return "NO_FONT";
        captcha.setFont(font);
        ByteArrayOutputStream png = new ByteArrayOutputStream();
        if (!captcha.out(png)) return "ERROR";
        return answer + "\t" + Base64.getEncoder().encodeToString(png.toByteArray());
    }

    public static void main(String[] args) throws IOException {
        BufferedReader in = new BufferedReader(new InputStreamReader(System.in, StandardCharsets.UTF_8));
        PrintWriter out = new PrintWriter(new OutputStreamWriter(System.out, StandardCharsets.UTF_8), true);
        for (String mode; (mode = in.readLine()) != null;) {
            try { out.println(render(mode)); }
            catch (Exception e) { out.println("ERROR"); }
        }
    }
}
