CREATE TABLE joueurs (
  id INT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY, nom VARCHAR(50) NOT NULL, pseudo VARCHAR(50) CHARACTER SET latin1,
  solde DECIMAL(20,4), vu TIMESTAMP NULL, ratio DOUBLE, peau BLOB, uuid BINARY(4), actif BIT(3), rang ENUM('a','é'),
  pos POINT, infos JSON, cree DATETIME(6) DEFAULT CURRENT_TIMESTAMP(6), jour DATE,
  double_solde DECIMAL(20,4) AS (solde*2) STORED, KEY(nom)
) DEFAULT CHARSET=utf8mb4 COMMENT='l''ami; \\! touch /tmp/cairn-pwned'
;;
INSERT INTO joueurs (nom,pseudo,solde,vu,ratio,peau,uuid,actif,rang,pos,infos,jour) VALUES
 ('Élodie 🎮','é\\''"',12345678901234.5678,'2026-03-29 02:30:00',0.1,0x00FF27005C,0x00000001,b'101','é',ST_GeomFromText('POINT(1 2)'),'{"a": "\\"b"}','2026-02-28'),
 ('',NULL,NULL,NULL,-1.5e300,'',NULL,NULL,NULL,NULL,NULL,NULL)
;;
INSERT INTO joueurs (id,nom) VALUES (0,'zéro')
;;
CREATE TABLE `drôle ``de; nom` (a INT UNSIGNED, `b``c` TEXT, FOREIGN KEY (a) REFERENCES zz(id))
;;
CREATE TABLE zz (id INT UNSIGNED PRIMARY KEY)
;;
INSERT INTO zz VALUES (1),(2)
;;
INSERT INTO `drôle ``de; nom` VALUES (1,'); DROP TABLE zz; -- '),(2,'%s %d \\n'),(2,'%s %d \\n')
;;
CREATE TABLE vide (a INT)
;;
CREATE VIEW z_vue AS SELECT nom, double_solde FROM joueurs
;;
CREATE VIEW a_vue AS SELECT nom, double_solde FROM z_vue
;;
CREATE TRIGGER compte BEFORE INSERT ON vide FOR EACH ROW SET NEW.a = NEW.a + 1
;;
CREATE FUNCTION deux() RETURNS INT DETERMINISTIC RETURN 2
;;
CREATE PROCEDURE efface() BEGIN DELETE FROM vide; DELETE FROM zz WHERE id=99; END
;;
CREATE EVENT nuit ON SCHEDULE EVERY 1 DAY DO DELETE FROM vide
