# De tijdbalk in de preview

Vragen van een klant op 18 december: "De tijdbalk is niet seekbaar nadat de preview is
afgespeeld", "Taufinity seek werkt niet meer" en "GSAP animeert niet bij scrubben". Alle
drie klopten. Het waren drie fouten in de preview, niet in de sjablonen, en ze zijn opgelost.

## Hoe het werkt

De banner draait in een eigen, afgeschermd frame; de pagina kan er niet in kijken.

1. In de banner zit een klein script (`func bannerBridge()` (commands/preview_server.go:486)). Dat meldt aan de pagina
   of er een tijdlijn is: `window.__taufinitySeek`, GSAP, of beide
   (`function findDriver(win)` (commands/preview_page.html:439)).
2. De pagina toont dan de tijdbalk (`function setupScrubber(info)` (commands/preview_page.html:487)). Zonder tijdlijn
   staat er "geen tijdlijn: als GIF of video wordt deze banner geweigerd".
3. Versleep je de balk, dan stuurt de pagina de tijd naar de banner
   (`type: "taufinity-seek"` (commands/preview_page.html:504)) en zet het script de banner op die tijd.

## Wat er mis was

| Vraag | Bevinding | Oplossing |
|---|---|---|
| Werkt de balk na het afspelen? | Een banner met alleen `__taufinitySeek`: ja, dat werkte. Met GSAP: nee. GSAP haalt een animatie van zijn globale tijdlijn zodra die klaar is, dus er was daarna niets meer om te verplaatsen. | De preview laat klare animaties op de tijdlijn staan: `function keepFinished(win)` (commands/preview_page.html:467). |
| Werkt `__taufinitySeek` samen met GSAP? | Nee, sinds v0.6.30. Toen ging de preview na jouw functie ook GSAP zelf verplaatsen. Riep jouw functie `tl.seek(t)` aan op een lopende tijdlijn, dan schoof GSAP het begin daarvan op en zette de tweede stap haar terug naar het begin. | De volgorde is omgedraaid, eerst GSAP en als laatste jouw functie: `win.__taufinitySeek(t);` (commands/preview_page.html:451). |
| Werkt een functie die laat komt? | Nee. De preview keek één keer, bij het laden van de pagina. Kwam `__taufinitySeek` of GSAP later, dan bleef de balk weg, of bleef GSAP stilstaan. | De preview blijft kijken en meldt de banner opnieuw: `setInterval(look,100)` (commands/preview_server.go:505). De balk houdt daarbij zijn plek. |

Een animatie die eindeloos herhaalt telt bij GSAP als miljoenen seconden, waardoor de balk
onbruikbaar was. De balk is dan 10 seconden lang, of wat je opgeeft in
`window.__taufinityDuration` (`function durationOf(win, tl)` (commands/preview_page.html:475)).

## Wat bewust zo blijft

- Verslepen zet GSAP op pauze. Opnieuw afspelen: herlaad de pagina.
- Tijdens het verslepen voert GSAP geen `onUpdate` en `onComplete` uit. Verandert je banner
  daar iets (een teller bijvoorbeeld), regel dat dan in `__taufinitySeek`.
- Een animatie met alleen CSS heeft geen tijdlijn voor de preview en krijgt dus geen balk.
- Dit gaat over de preview. Hoe een echte render de tijdlijn afloopt, bepaalt de render-kant.

## Hoe het is getest

In een echte Chrome, met de tests in `func TestSeekingWorksAfterPlaybackEnded` (commands/preview_seek_browser_test.go:92) en
`func TestLateSeekRegistrationStillScrubbed` (commands/preview_seek_browser_test.go:120). Voor de
oplossing faalden ze, met dezelfde klachten. De tests gebruiken een kleine namaak van GSAP
(`const miniGSAP` (commands/preview_seek_browser_test.go:23)), zodat er niets gedownload wordt. Tegen de echte GSAP 3.12.5 is
de uitkomst gelijk, voor en na de oplossing, ook voor een `gsap.timeline()` die klaar is. Zelf nadoen:

```bash
TAUFINITY_TEST_GSAP=/pad/naar/gsap.min.js go test ./commands -run 'TestSeekingWorks|TestLateSeek|TestPreviewSeekBrowser'
```
