package session

import "strings"

// These tables describe 1.66 million lines of real Claude Code, Codex, and Pi
// transcripts in aggregate. They hold no transcript text. Short lines, under
// 64 KiB, are records of text, code, and tool output. Long lines are 0.75% of
// lines but 48% of bytes, and 94% of a long line is base64.
const (
	longLinesPer10000     = 75
	longLineMinBytes      = 64 << 10
	longestLineBytes      = 8163854
	longLineLeadBytes     = 1368
	longLineBase64Percent = 94
)

// shortLineBytes is the mean length of each of 256 groups of short lines,
// equal in number and ordered by length.
var shortLineBytes = [256]int{
	82, 82, 82, 82, 82, 82, 82, 82, 82, 93, 105, 112, 116, 120, 122, 126,
	128, 128, 128, 128, 129, 136, 138, 145, 166, 203, 231, 285, 340, 342, 342, 344,
	344, 347, 379, 394, 394, 395, 395, 395, 395, 404, 438, 471, 491, 496, 505, 526,
	539, 541, 542, 549, 559, 571, 582, 593, 602, 611, 626, 638, 653, 666, 682, 693,
	703, 716, 728, 745, 766, 788, 802, 815, 830, 839, 844, 848, 850, 852, 853, 854,
	855, 857, 858, 860, 861, 864, 866, 869, 872, 875, 878, 883, 888, 890, 893, 897,
	899, 902, 904, 908, 912, 917, 926, 949, 972, 994, 1016, 1038, 1058, 1078, 1100, 1128,
	1159, 1194, 1236, 1275, 1310, 1337, 1344, 1346, 1356, 1384, 1387, 1387, 1388, 1391, 1395, 1396,
	1397, 1398, 1398, 1399, 1415, 1451, 1463, 1466, 1494, 1528, 1562, 1593, 1616, 1636, 1654, 1674,
	1692, 1711, 1730, 1749, 1765, 1780, 1792, 1807, 1826, 1846, 1869, 1892, 1918, 1944, 1969, 1999,
	2030, 2064, 2102, 2138, 2174, 2214, 2252, 2288, 2325, 2364, 2399, 2414, 2438, 2474, 2521, 2570,
	2630, 2701, 2758, 2799, 2849, 2904, 2955, 3003, 3056, 3110, 3154, 3192, 3231, 3286, 3349, 3413,
	3481, 3554, 3614, 3661, 3697, 3735, 3793, 3843, 3908, 3956, 4012, 4103, 4193, 4280, 4374, 4461,
	4533, 4601, 4671, 4749, 4833, 4927, 5031, 5138, 5259, 5373, 5508, 5649, 5804, 5995, 6141, 6300,
	6410, 6620, 6825, 7092, 7299, 7548, 7850, 8188, 8539, 8918, 9354, 9719, 10207, 10541, 11054, 11711,
	12515, 13484, 14570, 15597, 16963, 18635, 19455, 21006, 22863, 24525, 27250, 29348, 33154, 36789, 41756, 52501,
}

// longLineBytes is the same for long lines.
var longLineBytes = [256]int{
	65768, 66051, 66104, 66115, 66442, 66826, 67042, 67377, 67585, 67943, 68274, 68626,
	68683, 68826, 69146, 69515, 69839, 70257, 70678, 71201, 71531, 71623, 72139, 72700,
	73218, 73864, 74557, 75182, 76034, 76746, 77430, 78266, 79092, 79765, 80539, 81405,
	82514, 83842, 84843, 86036, 87265, 88446, 89834, 91102, 92159, 93100, 94014, 94932,
	96332, 97535, 99358, 100815, 102235, 103786, 105352, 107419, 109503, 111081, 112891, 114708,
	116786, 118785, 120723, 123192, 125551, 128081, 130459, 132807, 135206, 137783, 140109, 141927,
	144460, 147114, 148681, 150919, 152831, 154920, 157440, 159912, 162372, 164487, 166720, 168658,
	170920, 173437, 175277, 177757, 180069, 181892, 183564, 184713, 186683, 189133, 191001, 192640,
	194905, 197226, 199882, 202684, 205372, 208500, 211627, 214534, 216984, 219228, 221847, 225132,
	228064, 231238, 234548, 237661, 240830, 244047, 247707, 251419, 255277, 258388, 261918, 265926,
	270239, 274771, 278103, 281779, 285302, 288833, 292804, 296901, 300807, 304312, 307737, 310958,
	314479, 317244, 319893, 324106, 327950, 331686, 335651, 338877, 342928, 347090, 352500, 357433,
	361712, 365763, 370892, 375067, 379677, 383856, 388685, 393120, 398345, 402700, 408141, 413054,
	417943, 423203, 427789, 431212, 435115, 439732, 445055, 448362, 452868, 457330, 462812, 469097,
	473245, 478831, 485637, 491279, 496480, 502023, 506955, 511134, 515437, 520681, 525255, 530837,
	535919, 541665, 547680, 553236, 560542, 568514, 576178, 582679, 588260, 594154, 600732, 608333,
	617464, 624615, 631876, 641804, 650979, 659109, 668374, 676885, 685195, 694955, 706201, 716680,
	725115, 735028, 744536, 755073, 766137, 774978, 782757, 790535, 800264, 810821, 821478, 830181,
	839143, 849730, 858943, 869694, 878557, 889509, 899764, 909738, 919065, 928428, 942090, 955993,
	972204, 982387, 992673, 1006029, 1017167, 1031524, 1046657, 1058002, 1067344, 1079198, 1091543, 1106564,
	1122432, 1138657, 1156931, 1174017, 1191241, 1209187, 1231254, 1252939, 1274725, 1301576, 1324474, 1350641,
	1431568, 1620934, 1908103, 2695911,
}

// shortLineSuccessors lists 128 equally likely next bytes in short lines for
// each byte from 0x20. The byte 0x7f stands for any non-ASCII character.
var shortLineSuccessors = [96]string{
	"                  '(*--12=ACDIPRST[\\\\\\``aaaaaaaaaaabbbccccccdddeeeffffghiiiiiillmmnnnoooooppprrrrrsssssssttttttttttttuuvwwwwy{|}",
	"   !!((()*,---....///;=================================================================AN[[[\\\\abccdeeeffghiiiiiilmmnopqrrssssstv",
	"  ),,,,,,,,,,,,,,,,,,,,.//0122:::::::::::::::::::::::::::::::::::;T\\]aaabccccccddeeefghiiilmmmnoopppprrrrsssssttttttttttuuvw}}}}",
	"                                                        !##################################################11111223456789[\\cdefs",
	"    '((((((((((((/0111223?@ABCDDDEGHHHHPPPPPRSSSTTTTW\\abccddefffhilmnoppprrssssssssssttuvw{{{{{{{{{{{{{{{{{{{{{{{{{{{{{{{{{{{{{{",
	"    )+,-.222222222222222222222223333333333333333333333333333333333333333333333333333333333333333333333333;HH\\dddghqqqssssssvvvw}",
	"                                                #&&&&&&&&&&&&&&&&&&&&&&&&&&&&&&&&&&&&&&&&&&&&&&&&&&'1111112:[\\\\\\``acefglmnoprsst",
	"          \"%'''''''())))))*,,,,,,,,,-../:::;E\\\\\\\\\\\\\\\\\\\\]]`aabccdefghilllmmmmmnopprrsssssssssssssssssssssssssssssssttttttttttuvw}",
	"!#&''''((()))))))))))))-./0123CPT[[\\\\\\\\\\\\\\\\\\\\\\\\\\\\```aaaaaabbccccccdddeeeeeffffghhhiiijklllmmnnoopppprrrrrssssstttttttuvvwwx{{{{{",
	"                             \"'()))))))))),,,,,,,,,,,,,,,............::::::;;;;;;;;;;;;;;;;;;;;;;;=?[\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\]]``|}}",
	"                                   \"\"')********************************************,....//////////:AABCDEFILMNOPQRSTW\\\\\\\\\\\\\\`ctt",
	"                 ')++++++++++++++++--//00111223344556789=ABCDEFGHIJKLMNOPQRSTUVWXYZ\\\\\\\\\\\\\\\\\\\\abccdeeffghiijklmnopqrrssttuvvwxyz}",
	"                                          \"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"'01\\\\\\\\\\\\\\\\\\\\\\{{{{",
	"            --------00000111111122222223344444444555666777788889999\\aaaaaabbbbbcccccccccddddeeefffghiijllmmnoopprrrssssttttuuvwx",
	"                          \"\"*...../000111122333456789ST\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\aabcccccccdefggghijjllmmmmmnopprrssssstttttttttwwwwww",
	"  **............/////012ACRSU\\\\`aaabbcccccccccccddddeeefggghhhhhhhhiijjjjjjjjjjjjklmmmnoppppprrrrssssssssttttttttttttttuuvvvvwww",
	"   \"\"),,,,,,------.../000000000000011111111111122222222222223333344445555566666777778888899999:;AKTZ\\\\]aaabbbcccdddeeefffmopsx}}",
	"  \"\"),,--------.../0000000011111111122222222222333333444445555566666677777778888899999::BCFKMNPTZ\\\\]aaaaaaabbbcccdddeeefffhhmps}",
	"  \"\"),,,--------.../0000000000000001111122222233333444444555555555666666666667777788888899999::DFTZ\\\\]aaaaabbbcccdddeeefffmpsvx}",
	"   \"\",,------------------..///////000001111122222233333344444555556666677777888889999::AAAACDRTZ\\\\___aaabbbccccdddeeefffmprstvx}",
	"  \"\",,-----./0000000111111222222333333444444555555666666777777888888999999::ABCKMTYZ\\\\aaaaabbbbbccccdddddeeeeefffffghkmopqsuvwx}",
	"  \"\"\",,----------../00000001111111222223333333444445555556666677777788888899999::AMTTTYZ\\\\aaabbbbccccddddeeeeffffhjkmmprsuvwxyz}",
	"  \"\"\",,--------------../00000011111122222333334444445555566666777778888899999::AKLMNTVYZ\\\\aaaabbbbbccccddddeeeeffffhkmprstuvwxz}",
	" \"\",,------../00000011111122222233333344444455555566666677777788888899999999::ABDLNTVYZ\\\\aaaabbbbccccddddddeeeeeffffhkmprstuvwxz",
	" \"\",,-----./0000000111111222222333334444444555555666667777777888888999999::ABHKMPTYZ\\\\aaaabbbbccccdddddeeeeffffghkmnopqrstuvwxy}",
	" \"\",,------./0000001111112222223333334444445555556666667777778888888999999::AKMNPTXYZ\\\\aaaabbbbccccdddddeeeeffffghkmnpqrstuvwxyz",
	"                    \"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"/00001111112223344556789=[[[[[[\\\\\\\\\\\\cfffnnnnt{{{{{{{{{{{{{{",
	"                                              \"\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\acfrt",
	"   !'''////////////////////////////////<<<<=AACCELPRSSTTaaabbcccccdddeeeefffffghiillmnnnnopppppprrssssssssssssssstttttttuuvwy{{{",
	"                                                 \"$''/01123======================>>>>>>>>>>>>T[\\\\\\\\\\\\\\\\\\\\adeeeeeeeeeffnoprstt{{{",
	"                                       \"\"\"\"&&'((),,./////:;;;;;<<<<<<<<<<<<=>>>>>>>>>AIT[\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\``````bcest{{{}",
	"                                    \"'()*,................:::::::::::::::::::::::::::::::::::::;<=?????????????[\\\\\\\\\\\\\\\\\\\\\\\\`ir|",
	"                              0123@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@\\\\\\\\\\\\\\\\``aceeeeeeeeeeeeeeeeeeeeeefgghhhijlmmnnnoppprrstttv{",
	"      0123456789AAAAAAAAABBCCDDDEFGGGHIIIJKLLMNNNOPPPQQRRRSSTTUUVWXYZ_abbcccddddeffgggggghijklllmmmnnnnopppqrrrrssssttttuuvvwxyz",
	" +-/01122344567899AAABBCCDDEEFFGGHIIJJKLLMMNOOPQQRRSSTTUUVWXYYZ_aaaaaabcdeeeeefgghhiijkklllllmnoooopqqrrrrrrrrrstuuuuvwwxyyyyyyz",
	" +-/0123456789AAABCDEEFGHHIIJKKLLLMNOOOPPQRRSSTTUVWXYZ_aaaaaabcdefghhhhhhiijkllllllllllmnooooooooooooooooooooooooopqrrrstuuvwxyz",
	"   \"\"+,-/0123456789:AABBCCDDEEEEEFFGGHIIIIJKKLMMMNNOOPPQRRSSTUUVWXYZ\\_aaaabcdeeeeeeeeeeefghiiiiiiijklmnoooooooooopqrrsstuuuvwxyz",
	"  +-../0123456789=AAAAABCCDDDEEFFGHIJKLLMMNNNNNNOOPPQQRRRRRSSSSTTUVVWXXXYZ\\__aaabcdddeffffghijkllmmnnnnopqqrrrrstuvvvvwxxxxxxxyz",
	" +-/0011223344556677889AABBCCCDDEEFFGGHIIIJKLLMNNOOPQRRSSTTUUVWXYZ_aaaaabcdeeefghhiiiiiiiiijjklllmmnnooooooooppqrrrsstuuvwxxyyzz",
	" +,-/012344567899AAABBCCDDEEEEEEEFFGGHHIIJKKLLMMNNOOPPPQQRRSSTTUUVVWXYYZZ_aabcddeeefgghhhiiiiiijjkkllmmnnooopqrrrssttuuvwwxxyyzz",
	" +-/0112233445566778899AAABBCCDDEEEEFGGHHIIJJKLMMNNOOOPPQQRRSSTTTUUVVWXXYZ_aaaaaabcddeeeeffgghhiiijjkklmnnooooopqrsttuuuvwxxyyzz",
	"      ''''/0123456789ABCCDDDDDEFGHIIJKLLLLMMNNNOOPPQRRSSTTUVWXYZ_abcdddddddddddddddddddefffffghijklmmnnnnnnnnnnnopqrssttttuvwxyz",
	"+-/0011223344556677889AABBCCDDEEFFGGHHIIJJKKLLMMNOOPPQQRRSSSSSSTTUUVVWWXYYZZ_aaabbccddeefgghhiijjkkllmmnnooppqqrrsstuuvvwwxxyyzz",
	" +-/0112344556678899AABBCCDDEEEEFFGGHHIIIIIIJJKKLLMMNNOPQQRRSSTTUUVVWWXXYZZ_aabccdeeeeefgghhiiijjkkllmmnnooppqqrrssttuuvvwxxyyzz",
	"   +,-..../011122233445566778899AAABCCDDEEEFFGGHIIIIIJKLLLLLLMNOOPQRSSTTUUVWWXYYZ_aaabcdeeeefghiiiiiiiiiijklmmnoooopqrsstuuvwxyz",
	"  +-/01223456789AAABBCCCDDEEEEEFGGHIIIJKLLLMMNOOPPPQRSSTTUUVWXYZ\\_aaaaaaaabccdeeeeeeefghiiijjklmmnooooooooooopqqrrsssstuuvwxyyzz",
	"   +,-./0112234566789:AABBCCDDDEEEFFGGGHIIJKKLLMNNOOOOPPQRRSSSSTTTTTTTUUVVWXYZ_aaaaaabcdeeeeeeefghiijklmmnoooooooooopqrstuuvwxyz",
	" +-/0123456789AABBCCDDDEFFGGHIJKKLLMMMNNNNNNNNOOPPQRRRSSSSTTTUUVVWWXXYZ_abbbccdeffffghijkkllmmnnnnnnnopppppppqrrrsttuuuuuvvwwxyz",
	"  +-/0123456789AAABCDDDEEFGGHIIIIJKLLMMNNOOPPQRRRRRRRRSSTTTUUVWWXYYZ_aaaaaaaabcdeeefghhiiiijkllllmmnooopqrrrrrrrrrrrrstuuuvwxyyz",
	"+-/00112233445566778899AABBCCDDEEFFGGHHIIJJKKLLLMMNNOPPQQRRSSSTTUUVVWWXXYYZZ_aabbccddeeffgghhiijjkklmmnnooppqqrssttuuuuvvwwxxyyz",
	"   +-./0123456789AABCDDEEEEEFFGHIIJKLLLMMNNOOOPQRRSSTTUUVWXYYZ_aabcdeeeeeeeeeeeeeeeeeeeeeeeeeeeeeefghijklmnoooopqrsstuuuuuuvwxyz",
	"   +,-../0123456789ABCCDDEEEFGHHIIJKKKLMNOOOPQRSSSTTTTUVWXYZ_aaaabcccccdeeeeeeeeeefghhhiiiiiijkkklmnooooppqrsttttttttttuuuvwxyyz",
	"    -000000001122333456789AAABCDEEEFGHHIIJKLMMNOPQRSSTUVWXYZ\\_aaabcdeeeeeefghhhhhhhhhhhhhhhhhhiijklmnoooooooopqrrrrstuuvwxyyyyyz",
	"+-/0112234566789AABBCCDDEEFFGGHIIIIJKKLLMMNNNOOPPQRRRRSSSSTTTUUUVVWWXXYZ_abbcdefghiijkllmnnnnopppqqrrsssssssssssssttuuuuuuuvwxyz",
	"+-/0011223344566778899AAABCCDEEEEFFGGHHIIJJKKLLMMNNOOPPQRRSSTUUVVWWXXYZZ_aaaabcddeeeefghhiiijjkkllmmnoooooppqqrrssttuuvvwwxxyyzz",
	"+-/01122334455677899AABBCDDEEFFGHHIIJKKLLMNNOOPPQRRSSTTUUVVWWXYZZ_aaaaabbcddeeeefghhhhhhhhhhhhiiiiiijklmnooooopqqrrrrrsttuvwxxyz",
	"+-/0112233445566778899AABBCCDDEEFFGGHHIIJJKKLLMMNNOPPQQRRSSTTTUUVVWWXXYYZZ___aabbccddeeffgghhiijjkklmmnnooppqqrrssttuuvvwwxxyyzz",
	" +-/01122334455678899AABBCCDDEEFFGGHHIIJKKLLMMNNOOPPQQRRSSTTUUVVWWXXYYZZ\\_aabccdeeffgghhiijjkklmmnnoooooooopqqrrssttuuvvwwxxyyzz",
	"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"+-/01122334567889AABCCDDEEFFGGHIIJKKLMMNNOPPQQRSSTTUUVVWWXXYZ\\\\_aabccdeeffgghhiijjkklmmnnooppqqrrssttuuvvwxyyz",
	" \"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"'''-..0011234:LPST[\\\\\\\\\\\\\\\\\\\\\\\\\\]]]]]]]]]]]]]]]]]]]]]]]`abbccddeefhikllmnoprrrrrrrrsstttw{{{{{{{{{{{{{{{{{{{{{{",
	"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\nnnnnnnnnnnnnnnnnnnnnnnnnnnnnnnnnnnnnnnnnnnnnnnnnnntttttttttttttt",
	"                \"'(((((())))))*+,,,,,,,,,,,,,,,,,,,,,,,,,,,,,,,,,,,,,,,,,,,,,,..::;;;=[\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\]``ss}}}}}}}}}}}}}}}}}}",
	"   ##$$((((()+-.//1234===ABLT[[[[[[[[[[\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\^^^^^^^^^^^^^^^^^^^^^^^^^^^^^^^^^^^^^^^^^^^^^^^^^`acdefgillmoprstv{|}\x7f\x7f",
	"000125ACMPST_________aaaabbbcccccccccdddeefghiiiiiiiiiiiiikllmmmmmmmnooopppppprrrrrrrsssssssttttttttttttttttttttttttttttuuuuuvww",
	"                                  $))),,,,,,,,,,,,-.........///::;<@ACS[\\\\\\\\````aaabcccdddeeffggghijlmmmmmnoppprrrsssssttttuvw{~",
	"     \"-012356789abbbccccccccdddddddefgggggggiiiiklllllllllllmmmmmnnnnnnnnnnnnnnnnppprrrrrrrrrssssssssstttttttttttttttttuuuvvvwyy",
	"  \"----...//0001112223334444555666777888999FS\\_aaaaaaaaaaaabbbcccdddeeeeeeeeeeeeeefffiiiijjllllllllmoooooooooooprrrrrsstuuuuuyyy",
	"  \"--//0123456789aaaaaaaaaaabcccdeeeeeeeeeeefhhhhhhhhhhhhhhhhhiiikkkkkkkllllllmoooooooooooooooooooooooooopprrrrrrstttttttttuuuwy",
	"                      \"\"\"\"\"\"\"\"\"\"\"(),,---../0123456789:AM\\\\\\____`aaaaabbbcddeeeeeeeeeeeeeeeeeeeeeeeeeeeeefgiiiiiiiiilooooorsssuuy",
	"                 \"\"\"\"\"\"(,,--..//12358:\\__aaaaaabccccddddddddeeefffglllmmmnnnnnnnnnnnnppqqrrrrrrrrrrrrrrsssssssssssssttttvvwxxxxy",
	"          \"(---./00112233445566778899==U\\_aaaaaaaaaaaabbccddeeeeeeefffffffiiiiiiiiiiiiiiiiiiiikllmoooooooooooooooorrrrrstttuuuuy",
	"                 \"\"\"\"(),,--../:;ABCDELU\\_____aaaabceeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeegghhhhhhiiiiiiiiiiillmnnnoooprrrrrsssstuuuy",
	"          \"\"\"\"\"\"\"(),-./:\\___`aaaaaaaaaaaaaaaeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeiiiiiiiiiiiilmooooooooooooprrrrrsttuuy",
	"-/aabccccdddddddeeeeeeefffggggkllllllllmmmmnnnnnnnnnnnnnnnnnnnnnnnnnnnnnnnnoooooooooooooppprrrsssssssssssstttttttttttttttttvvvxz",
	"/0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZaaaaaaaaaaaaaaaaaaaaaaaaabcdeeeeeeeeeeefghijklmmmmmmmnoooopqrsssssssssssssssssssstuuuuvwxyz",
	"            \"\"%,,--..///12345:ABCEFGIRSU\\\\___`aabddeeeeeeeeeeeeeeeeeeeeeeeeeeeeeefggiiiiiiiiiiiiiiiiiklnnnopqssssssstttttttttuwy",
	"         \"\"\"\"(,,,--./:\\____`aaaaaaaaaaabddddeeeeeeeeeeeeeeeeeeeeefiiiiiiiiiiiiiklllllllllllllloooooooooprssssssssttttuuuuvyyyyy}",
	"      \"\"\",-./:MT\\_aaaaaaaaaaaaaaaaaabbcccccdddeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeiiiiiiiiiijklmmmmmmmnooooooooopppppppppppppsssstuuy",
	"                  \"\"\"#'(+,---./12:IT\\\\\\\\\\__`aaaaacccccddddddddddddeeeeeeefggggggggggiiikkllmnoooooppssssssssssttttttttttttttuuvy",
	"       -abccddddddddeffgijkkkklllllllmmmmmmmmmnnnnnnnnnnnnnnnnnnnnnnnnnnooooopppprrrrrrrrrrrrrrrrrrsssttttttuuuuuuuuuuvvvwwwwxxx",
	"    \"\"\"%(,-./:\\____aaaaaaaaaaaaaaaaabdeeeeeeeeeeeeeeeeeeeeeehhiiiillllllllllmnooooooooppppprrrrrrrrrrrrsssttttttttuuuuuuuuuuuuxy",
	" \"+-./0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ_abcdefghijkllmnopqrstuuuuuuuuuuuuuuuuuuuuuuuuuuuuuuuuuuuuuuuuuuuuuuuuuuuuuuuuuuuvwxyz",
	"              \"\"'(,-.//CT\\_aaaaaaaccccdddeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeegiiiiiiiiiikkkklmmnnnnooooooooooorrssssstttttuuuuvvwyyyy",
	"                     \"\"\"\"\"\"(),,,-....///::S\\\\_`aaaaaccceeeeeeeeeeeeeeeeeghhhiiiiiiiikkkkloooopprsssssssstttttttttttttttttttuuuwy",
	"               \"\"\"\"(),-../333:I\\\\\\____aaaaaaaacceeeeeeeeeeeeeeefhhhhhhhhhhhhhhhhhhiiiiiiiiiiilmoooooooooopprrrrrrsssssttuuwyyyy}",
	"   0_aabbbbcccdddddeeeeeeeeeeeefgggiiiillllllllllllmmmmnnnnnnnnnnnnnnopppprrrrrrrrrrrrrsssssssssssssssssstttttttttttttttttttttux",
	" /012345678DTXaaaaaaaaaaaaabceeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeefghiiiiiiiiiiiiiiiiiiiiiiiiiiiiiiiimnoooooooprstuvy",
	"         \",-./034:ABCMORSTUW\\__aaaaaaaaaaacdddeeeeeeeeeehhhhhhhhhhhhhhhiiiiiiiiiiiiiiklnnnnnnnoooooooooooooooooprrrrrrrssssstuwx",
	"        \"\"\"\",,--..////////012345689:;ABCDEFILMOPRSTVY\\\\__aaaccdeeeeeeefghiiiiilmopppppppprsttttttttttttttttttttttttttttttttuxyyz",
	"                               \"\"\"\"'(),,,--.../:ACDIMNOPRST\\\\\\__`abcdeegilllmnnoooooooooooppppppppppppppppppppppppppprssssssttwz",
	"+-/00112233445566778899AABBCDEEFFGHIJJKLLMMNNOPQQRRSTUUVVWXYYZZ_aaaaabbccddeeeeeeeeeeeeeeffgghhiijkkllmmnooppqrrssttuuvvwwxxyyzz",
	"           \"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"\"'\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\\acilnprst{}",
	"                                                                                 ---S[\\\\\\\\\\\\\\\\\\\\\\\\^abccdefilmnoprsstuw||||||||||",
	"       \"))))))),,,,,,,,,,,,,,,,,,,,,,,,,,,,,,,,,,,,,,,,,,,,,,,,,,,,,,,,,./;;;>\\\\\\\\\\\\\\\\\\\\\\\\\\]]]]]]]]]]]``}}}}}}}}}}}}}}}}}}}}}}}}",
	"   /////////////////////////////////////////////////////////////////////////////////////////////////123::\\\\^``a~~~~~~~~~~~~~~~~~",
	"                                                     \")112345678@CS[\\\\\\\\\\\\\\]`cdlmnrssstt\x7f\x7f\x7f\x7f\x7f\x7f\x7f\x7f\x7f\x7f\x7f\x7f\x7f\x7f\x7f\x7f\x7f\x7f\x7f\x7f\x7f\x7f\x7f\x7f\x7f\x7f\x7f\x7f\x7f\x7f\x7f\x7f\x7f\x7f\x7f\x7f\x7f\x7f\x7f\x7f",
}

// nonASCIIEntriesPer65536 is how often an ASCII byte is followed by a non-ASCII
// character, too rarely for shortLineSuccessors.
const nonASCIIEntriesPer65536 = 29

// nonASCIICharacters repeats the most common non-ASCII characters by share.
var nonASCIICharacters = []rune(strings.Repeat("\u2500", 25) + strings.Repeat("\u2014", 20) + strings.Repeat("\u2026", 6) +
	strings.Repeat("\u00b7\u2713\u2020", 5) + strings.Repeat("\u3010\u3011", 4))
