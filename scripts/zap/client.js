// ZAP HTTP sender script. Gives each request its own client address, so the app's
// rate limits do not block the scan, and tags active-scan requests in the app log.
var ThreadLocalRandom = Java.type("java.util.concurrent.ThreadLocalRandom");
var ACTIVE_SCANNER = 2; // HttpSender.ACTIVE_SCANNER_INITIATOR

function octet() {
  return ThreadLocalRandom.current().nextInt(1, 255);
}

function sendingRequest(msg, initiator, helper) {
  var header = msg.getRequestHeader();
  header.setHeader("X-Forwarded-For", "10." + octet() + "." + octet() + "." + octet());
  header.setHeader("X-Request-ID", initiator == ACTIVE_SCANNER ? "zap-attack" : "zap-other");
}

function responseReceived(msg, initiator, helper) {}
